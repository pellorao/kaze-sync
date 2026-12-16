// Package blobstore stores file contents addressed by their SHA-256.
package blobstore

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"kaze-sync/internal/proto"
)

// refreshAge is the age from which Use refreshes a block's modification time. It must be well below
// the minAge of SweepBlobs: a block that is older is refreshed before it is referenced again.
const refreshAge = 10 * time.Minute

var ErrHashMismatch = errors.New("blobstore: content does not match hash")

// Hash is the project's hash type, see proto.Hash.
type Hash = proto.Hash

// ParseHash parses 64 lowercase hexadecimal digits.
func ParseHash(s string) (Hash, error) {
	var h Hash
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != len(h) || s != hex.EncodeToString(b) {
		return h, fmt.Errorf("blobstore: invalid hash %q", s)
	}
	copy(h[:], b)
	return h, nil
}

func HashReader(r io.Reader) (Hash, int64, error) {
	var h Hash
	d := sha256.New()
	n, err := io.Copy(d, r)
	d.Sum(h[:0])
	return h, n, err
}

type Store struct {
	dir string
	mu  sync.RWMutex // Put and Use hold it shared; SweepBlobs holds it exclusively while it removes one blob
}

// Open creates the store's directories. They are never symbolic links: root runs Open (install) over a tree
// the service user writes to, and MkdirAll would follow a link planted there.
func Open(dir string) (*Store, error) {
	for _, sub := range []string{"blobs", "tmp"} {
		if fi, err := os.Lstat(filepath.Join(dir, sub)); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
			return nil, fmt.Errorf("blobstore: %s is a symbolic link", filepath.Join(dir, sub))
		}
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			return nil, err
		}
	}
	return &Store{dir: dir}, nil
}

func (s *Store) blobPath(h Hash) string {
	x := h.String()
	return filepath.Join(s.dir, "blobs", x[:2], x[2:4], x)
}

func (s *Store) Has(h Hash) (bool, error) {
	_, err := os.Stat(s.blobPath(h))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Size returns the size of a block; ok is false when it does not exist.
func (s *Store) Size(h Hash) (n int64, ok bool, err error) {
	fi, err := os.Stat(s.blobPath(h))
	if errors.Is(err, fs.ErrNotExist) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return fi.Size(), true, nil
}

// Use reports whether a block exists and, when it is old, refreshes its modification time, so that a
// sweep cannot remove it between now and the commit that references it (the grace period of SweepBlobs).
func (s *Store) Use(h Hash) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p := s.blobPath(h)
	fi, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err == nil && time.Since(fi.ModTime()) > refreshAge {
		now := time.Now()
		err = os.Chtimes(p, now, now) // the blob cannot vanish here: the only removal holds the write lock
	}
	return err == nil, err
}

// syncWorkers is how many blocks of a Writer are on their way to disk at once. The fsync of a file is a wait for
// the disk, not work: with several at once the file system commits them together (on the test disk one fsync took
// 8 ms alone and 0.4 ms with 16 in flight).
const syncWorkers = 16

// Writer stores the blocks of one upload. Each block is written, verified, synced and renamed by one of up to
// syncWorkers goroutines, so that the creations and the fsyncs overlap. Wait returns when every block is on disk
// under its name: the caller answers the client only after it, so a stored block is as durable as with a Put per
// block.
type Writer struct {
	s   *Store
	sem chan struct{}
	wg  sync.WaitGroup
	mu  sync.Mutex
	err error
}

func (s *Store) NewWriter() *Writer { return &Writer{s: s, sem: make(chan struct{}, syncWorkers)} }

// Put stores the block with hash h and content data in the background (data is copied: the caller may reuse it).
// It blocks while syncWorkers blocks are in flight. A content that does not hash to h makes Wait return ErrHashMismatch.
func (w *Writer) Put(h Hash, data []byte) {
	w.sem <- struct{}{}
	w.wg.Add(1)
	b := append(w.buf(), data...)
	go func() {
		defer func() { <-w.sem; w.wg.Done(); bufPool.Put(&b) }()
		if err := w.s.put(h, b); err != nil {
			w.mu.Lock()
			if w.err == nil {
				w.err = err
			}
			w.mu.Unlock()
		}
	}()
}

var bufPool = sync.Pool{New: func() any { b := make([]byte, 0, 256<<10); return &b }}

func (w *Writer) buf() []byte { return (*bufPool.Get().(*[]byte))[:0] }

// Wait blocks until every Put has finished and returns the first error.
func (w *Writer) Wait() error {
	w.wg.Wait()
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}

// Put reads r to the end, verifies it hashes to h, and stores it read-only.
// Concurrent Puts of the same hash all succeed and leave one copy.
func (s *Store) Put(h Hash, r io.Reader) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	return s.put(h, data)
}

// put writes data to a temporary file, verifies it hashes to h, makes it durable and moves it to the name of its hash.
func (s *Store) put(h Hash, data []byte) error {
	if Hash(sha256.Sum256(data)) != h {
		return ErrHashMismatch
	}
	f, err := os.CreateTemp(filepath.Join(s.dir, "tmp"), "put-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(f.Name(), 0o444); err != nil {
		return err
	}
	dst := s.blobPath(h)
	_, statErr := os.Stat(filepath.Dir(dst))
	newDirs := statErr != nil
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	s.mu.RLock() // a sweep must not remove the old copy of dst after it was judged, and thus the new one
	defer s.mu.RUnlock()
	if err := os.Rename(f.Name(), dst); err != nil {
		// Windows cannot replace the read-only copy a concurrent Put just stored.
		if ok, _ := s.Has(h); ok {
			return nil
		}
		return err
	}
	// The rename is durable only once the directory is: the database may soon reference this blob.
	dir := filepath.Dir(dst)
	if err := syncDir(dir); err != nil {
		return err
	}
	if newDirs { // the fan-out directories were created now: their own entries must reach the disk too
		for _, d := range []string{filepath.Dir(dir), filepath.Join(s.dir, "blobs")} {
			if err := syncDir(d); err != nil {
				return err
			}
		}
	}
	return nil
}

// syncDir flushes a directory's entries to disk (a variable so that tests can observe it). Windows cannot sync a
// directory; the server runs on Linux there, only the tests run on Windows.
var syncDir = func(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func (s *Store) Open(h Hash) (*os.File, error) { return os.Open(s.blobPath(h)) }

// SweepBlobs removes the blobs whose first hash byte is in [lo, hi), for which
// keep returns false and that are older than minAge. It returns the number removed.
// Splitting the hash space lets a caller hold only part of the referenced hashes
// in memory at a time.
func (s *Store) SweepBlobs(lo, hi int, keep func(Hash) bool, minAge time.Duration) (removed int, err error) {
	now := time.Now()
	for b := lo; b < hi; b++ {
		root := filepath.Join(s.dir, "blobs", fmt.Sprintf("%02x", b))
		err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if p == root && errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if d.IsDir() {
				return nil
			}
			if h, perr := ParseHash(d.Name()); perr != nil || keep(h) { // before Info: a referenced blob needs no stat
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				return err
			}
			if now.Sub(fi.ModTime()) <= minAge {
				return nil
			}
			s.mu.Lock() // look again: a Put or Use may have renewed the blob since it was judged
			defer s.mu.Unlock()
			if fi, err = os.Lstat(p); err != nil {
				if errors.Is(err, fs.ErrNotExist) { // another sweep removed it between the judgement and the lock
					return nil
				}
				return err
			}
			if time.Since(fi.ModTime()) <= minAge {
				return nil
			}
			removed++
			return os.Remove(p)
		})
		if err != nil {
			return removed, err
		}
	}
	return removed, nil
}

// SweepTmp removes temp files of interrupted Puts older than maxAge.
func (s *Store) SweepTmp(maxAge time.Duration) (removed int, err error) {
	ents, err := os.ReadDir(filepath.Join(s.dir, "tmp"))
	if err != nil {
		return 0, err
	}
	for _, e := range ents {
		if fi, err := e.Info(); err == nil && !e.IsDir() && time.Since(fi.ModTime()) > maxAge {
			if err := os.Remove(filepath.Join(s.dir, "tmp", e.Name())); err != nil {
				return removed, err
			}
			removed++
		}
	}
	return removed, nil
}
