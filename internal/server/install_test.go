package server

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"kaze-sync/internal/version"
)

type fakeSystem struct {
	t       *testing.T
	in      *Installer
	root    string // fake "/"
	data    string
	out     bytes.Buffer
	cmds    []string
	overlay bool
	chowned []string
	owners  map[string]int // path -> last uid given
	failCmd string
}

func newFakeSystem(t *testing.T) *fakeSystem {
	t.Helper()
	dir := t.TempDir()
	f := &fakeSystem{t: t, owners: map[string]int{}, root: filepath.Join(dir, "root"), data: filepath.Join(dir, "mnt", "kaze-sync")}
	self := filepath.Join(dir, "self-binary")
	os.WriteFile(self, []byte("binary v1"), 0o755)
	f.useManager(&procd)
	f.in = &Installer{
		Root: f.root, Self: self, Out: &f.out,
		InstalledVersion: func(string) (string, error) { return version.Version, nil },
		Run: func(name string, args ...string) error {
			line := name + " " + strings.Join(args, " ")
			f.cmds = append(f.cmds, line)
			if f.failCmd != "" && strings.Contains(line, f.failCmd) {
				return os.ErrInvalid
			}
			return nil
		},
		SameDevice: func(string) (bool, error) { return f.overlay, nil },
		Lookup:     func(string) (int, int, error) { return 32768, 32768, nil },
		Chown:      func(p string, uid, gid int) error { f.chowned = append(f.chowned, p); f.owners[p] = uid; return nil },
	}
	return f
}

// useManager makes the fake root look like a system run by svc only.
func (f *fakeSystem) useManager(svc *service) {
	for _, s := range []*service{&procd, &systemd, &openrc} {
		os.RemoveAll(filepath.Join(f.root, s.probe))
	}
	p := filepath.Join(f.root, svc.probe)
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, nil, 0o755)
}

func (f *fakeSystem) install(o InstallOptions) error {
	o.Data = f.data
	return f.in.Install(o)
}

func (f *fakeSystem) hasCmd(sub string) bool {
	for _, c := range f.cmds {
		if strings.Contains(c, sub) {
			return true
		}
	}
	return false
}

func TestInstallFirstTime(t *testing.T) {
	t.Parallel()
	f := newFakeSystem(t)
	f.failCmd = "uci -q delete" // no rule to delete on a fresh router
	if err := f.install(InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(f.data, "kaze-syncd")); string(b) != "binary v1" {
		t.Fatal("binary not copied")
	}
	if fi, _ := os.Stat(filepath.Join(f.data, "kaze-syncd")); fi.Mode().Perm() != 0o755 {
		t.Fatalf("binary mode %v", fi.Mode())
	}
	// Database, port in range, self-signed certificate with a printed fingerprint.
	db, err := OpenDB(filepath.Join(f.data, "var", "meta.db"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if v, _ := schemaVersion(db); v != SchemaVersion {
		t.Fatalf("schema %d", v)
	}
	m := regexp.MustCompile(`^:(\d+)$`).FindStringSubmatch(MetaString(db, "listen"))
	if m == nil || m[1] < "20000" || m[1] > "59999" {
		t.Fatalf("listen %q", MetaString(db, "listen"))
	}
	if !regexp.MustCompile(`fingerprint: sha256:[0-9a-f]{64}`).MatchString(f.out.String()) {
		t.Fatalf("output:\n%s", f.out.String())
	}
	// Init script.
	script, _ := os.ReadFile(filepath.Join(f.root, "etc/init.d/kaze-sync"))
	for _, want := range []string{"START=99", "USE_PROCD=1", "procd_set_param command " + f.data + "/kaze-syncd run --data " + f.data,
		"procd_set_param user kaze-sync", "procd_set_param respawn", "procd_set_param stderr 1"} {
		if !strings.Contains(string(script), want) {
			t.Errorf("init script lacks %q", want)
		}
	}
	if fi, _ := os.Stat(filepath.Join(f.root, "etc/init.d/kaze-sync")); fi.Mode().Perm() != 0o755 {
		t.Fatal("init script not executable")
	}
	// sysupgrade.conf, user creation, service start, no firewall rule left behind.
	conf, _ := os.ReadFile(filepath.Join(f.root, "etc/sysupgrade.conf"))
	if string(conf) != "/etc/init.d/kaze-sync\n/etc/rc.d/S99kaze-sync\n" {
		t.Fatalf("sysupgrade.conf = %q", conf)
	}
	if !f.hasCmd("user_add kaze-sync") || !f.hasCmd("group_add kaze-sync") {
		t.Fatalf("user creation missing: %v", f.cmds)
	}
	last := f.cmds[len(f.cmds)-2:]
	if last[0] != "/etc/init.d/kaze-sync enable" || last[1] != "/etc/init.d/kaze-sync restart" {
		t.Fatalf("service commands %v", last)
	}
	if f.hasCmd("uci set") || f.hasCmd("firewall reload") {
		t.Fatalf("firewall touched without --wan: %v", f.cmds)
	}
	// The service user owns what it writes.
	owned := strings.Join(f.chowned, " ")
	for _, want := range []string{f.data + "/var", "var/meta.db", "var/blobs", "var/tmp", "key.pem"} {
		if !strings.Contains(owned, want) {
			t.Errorf("%s not chowned: %s", want, owned)
		}
	}
	// <data> and the binary are root's and 0755; the service user owns only <data>/var (0700).
	bin := filepath.Join(f.data, "kaze-syncd")
	if f.owners[f.data] != 0 || f.owners[bin] != 0 || f.owners[filepath.Join(f.data, "var")] != 32768 {
		t.Errorf("owners %v", f.owners)
	}
	for p, mode := range map[string]os.FileMode{f.data: 0o755, bin: 0o755, filepath.Join(f.data, "var"): 0o700} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != mode {
			t.Errorf("%s mode %v, want %v", p, fi, mode)
		}
	}
}

func TestInstallRefusesRootFilesystem(t *testing.T) {
	t.Parallel()
	f := newFakeSystem(t)
	f.overlay = true
	if err := f.install(InstallOptions{}); err == nil || !strings.Contains(err.Error(), "root file system") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(f.data); err == nil {
		t.Fatal("data directory created on the overlay")
	}
	if len(f.cmds) != 0 {
		t.Fatalf("commands ran: %v", f.cmds)
	}
}

func TestInstallOnOtherLinux(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		svc      *service
		file     string
		mode     os.FileMode
		wantText []string
		wantCmds []string
	}{
		{&systemd, "etc/systemd/system/kaze-sync.service", 0o644,
			[]string{"ExecStart=%[1]s/kaze-syncd run --data %[1]s", "RequiresMountsFor=%[1]s", "User=kaze-sync", "Restart=on-failure",
				"NoNewPrivileges=yes", "ProtectSystem=strict", "ProtectHome=yes", "ReadWritePaths=%[1]s/var", "PrivateTmp=yes"},
			[]string{"systemctl daemon-reload", "systemctl enable kaze-sync", "systemctl restart kaze-sync"}},
		{&openrc, "etc/init.d/kaze-sync", 0o755,
			[]string{"supervisor=supervise-daemon", "command=%[1]s/kaze-syncd", `command_args="run --data %[1]s"`, "command_user=kaze-sync", "respawn_delay=5"},
			[]string{"rc-update add kaze-sync default", "rc-service kaze-sync restart"}},
	} {
		f := newFakeSystem(t)
		f.useManager(c.svc)
		f.overlay = true // not checked outside OpenWrt: the data directory may be on the root file system
		if err := f.install(InstallOptions{}); err != nil {
			t.Fatal(err)
		}
		text, _ := os.ReadFile(filepath.Join(f.root, c.file))
		for _, w := range c.wantText {
			if w = strings.ReplaceAll(w, "%[1]s", f.data); !strings.Contains(string(text), w) {
				t.Errorf("%s lacks %q", c.file, w)
			}
		}
		if fi, _ := os.Stat(filepath.Join(f.root, c.file)); fi.Mode().Perm() != c.mode {
			t.Errorf("%s mode %v", c.file, fi.Mode())
		}
		if !f.hasCmd("useradd --system") || !f.hasCmd("adduser -S -D -H -G kaze-sync") {
			t.Errorf("user creation missing: %v", f.cmds)
		}
		if f.hasCmd("user_add") || f.hasCmd("uci") {
			t.Errorf("OpenWrt steps ran: %v", f.cmds)
		}
		if _, err := os.Stat(filepath.Join(f.root, "etc/sysupgrade.conf")); err == nil {
			t.Error("sysupgrade.conf written")
		}
		if got := strings.Join(f.cmds[len(f.cmds)-len(c.wantCmds):], "|"); got != strings.Join(c.wantCmds, "|") {
			t.Errorf("commands %v, want %v", f.cmds, c.wantCmds)
		}
		if !strings.Contains(f.out.String(), "open this TCP port") {
			t.Errorf("no firewall hint:\n%s", f.out.String())
		}
		f.cmds = nil
		if err := f.in.AdminPassword(f.data); err != nil {
			t.Fatal(err)
		}
		if len(f.cmds) != 1 || f.cmds[0] != c.wantCmds[len(c.wantCmds)-1] {
			t.Errorf("admin-password commands %v", f.cmds)
		}
	}
}

// The unit lets the service write only below <data>/var; a data directory or certificate under /home would
// vanish under ProtectHome=yes.
func TestSystemdUnitProtectsHome(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		data  string
		certs []string
		want  string
	}{
		{"/var/lib/kaze-sync", nil, "yes"},
		{"/var/lib/kaze-sync", []string{"/etc/ssl/c.pem", "/etc/ssl/k.pem"}, "yes"},
		{"/home/u/kaze", nil, "read-only"},
		{"/root/kaze", nil, "read-only"},
		{"/var/lib/kaze-sync", []string{"/home/u/c.pem", "/home/u/k.pem"}, "read-only"},
		{"/var/lib/kaze-sync", []string{"/run/user/1000/c.pem"}, "read-only"},
		{"/homestead/kaze", nil, "yes"},
	} {
		f := newFakeSystem(t)
		if err := f.in.writeService(&systemd, c.data, c.certs); err != nil {
			t.Fatal(err)
		}
		text, _ := os.ReadFile(filepath.Join(f.root, systemd.file))
		for _, w := range []string{"ProtectHome=" + c.want + "\n", "ReadWritePaths=" + c.data + "/var\n", "ExecStart=" + c.data + "/kaze-syncd run"} {
			if !strings.Contains(string(text), w) {
				t.Errorf("data %s, certs %v: unit lacks %q:\n%s", c.data, c.certs, w, text)
			}
		}
	}
}

func TestInstallRefusesWANAndUnknownManager(t *testing.T) {
	t.Parallel()
	f := newFakeSystem(t)
	f.useManager(&systemd)
	if err := f.install(InstallOptions{WAN: true}); err == nil || !strings.Contains(err.Error(), "--wan") {
		t.Fatalf("--wan on systemd: %v", err)
	}
	for _, s := range []*service{&procd, &systemd, &openrc} {
		os.RemoveAll(filepath.Join(f.root, s.probe))
	}
	if err := f.install(InstallOptions{}); err == nil || !strings.Contains(err.Error(), "no supported service manager") {
		t.Fatalf("unknown manager: %v", err)
	}
	if _, err := os.Stat(f.data); err == nil || len(f.cmds) != 0 {
		t.Fatalf("something was installed: %v", f.cmds)
	}
}

func TestInstallIsRepeatable(t *testing.T) {
	t.Parallel()
	f := newFakeSystem(t)
	if err := f.install(InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	db, _ := OpenDB(filepath.Join(f.data, "var", "meta.db"), false)
	listen := MetaString(db, "listen")
	SetMeta(db, "admin_password_hash", "keep")
	db.Close()
	cert1, _ := os.ReadFile(filepath.Join(f.data, "var", "tls", "cert.pem"))
	os.WriteFile(f.in.Self, []byte("binary v2"), 0o755)
	f.out.Reset()
	if err := f.install(InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	db, _ = OpenDB(filepath.Join(f.data, "var", "meta.db"), false)
	defer db.Close()
	if MetaString(db, "listen") != listen || MetaString(db, "admin_password_hash") != "keep" {
		t.Fatal("upgrade changed port or data")
	}
	if cert2, _ := os.ReadFile(filepath.Join(f.data, "var", "tls", "cert.pem")); !bytes.Equal(cert1, cert2) {
		t.Fatal("certificate regenerated")
	}
	if b, _ := os.ReadFile(filepath.Join(f.data, "kaze-syncd")); string(b) != "binary v2" {
		t.Fatal("binary not upgraded")
	}
	conf, _ := os.ReadFile(filepath.Join(f.root, "etc/sysupgrade.conf"))
	if strings.Count(string(conf), "kaze-sync") != 2 {
		t.Fatalf("sysupgrade.conf duplicated lines: %q", conf)
	}
	// --listen changes the port.
	if err := f.install(InstallOptions{Listen: ":41873"}); err != nil {
		t.Fatal(err)
	}
	db2, _ := OpenDB(filepath.Join(f.data, "var", "meta.db"), false)
	defer db2.Close()
	if MetaString(db2, "listen") != ":41873" {
		t.Fatal("--listen ignored")
	}
}

func TestInstallKeepsExistingSysupgradeConf(t *testing.T) {
	t.Parallel()
	f := newFakeSystem(t)
	os.MkdirAll(filepath.Join(f.root, "etc"), 0o755)
	os.WriteFile(filepath.Join(f.root, "etc/sysupgrade.conf"), []byte("# mine\n/etc/foo"), 0o644)
	if err := f.install(InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	conf, _ := os.ReadFile(filepath.Join(f.root, "etc/sysupgrade.conf"))
	if string(conf) != "# mine\n/etc/foo\n/etc/init.d/kaze-sync\n/etc/rc.d/S99kaze-sync\n" {
		t.Fatalf("sysupgrade.conf = %q", conf)
	}
}

func TestInstallFirewallRule(t *testing.T) {
	t.Parallel()
	f := newFakeSystem(t)
	if err := f.install(InstallOptions{WAN: true, Listen: ":41873"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"uci set firewall.kaze_sync=rule", "uci set firewall.kaze_sync.name=kaze-sync", "uci set firewall.kaze_sync.src=wan",
		"uci set firewall.kaze_sync.proto=tcp", "uci set firewall.kaze_sync.dest_port=41873", "uci set firewall.kaze_sync.target=ACCEPT",
		"uci commit firewall", "/etc/init.d/firewall reload"} {
		if !f.hasCmd(want) {
			t.Errorf("missing command %q in %v", want, f.cmds)
		}
	}
	// Without --wan the rule is deleted (delete succeeding means it existed: commit and reload).
	f.cmds = nil
	if err := f.install(InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	if !f.hasCmd("uci -q delete firewall.kaze_sync") || !f.hasCmd("uci commit firewall") || !f.hasCmd("firewall reload") {
		t.Fatalf("rule not removed: %v", f.cmds)
	}
	// When there was no rule (delete fails) nothing is reloaded.
	f.cmds, f.failCmd = nil, "uci -q delete"
	if err := f.install(InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	if f.hasCmd("firewall reload") {
		t.Fatal("firewall reloaded needlessly")
	}
}

func writeCertPair(t *testing.T, dir string) (certFile, keyFile string) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "x"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	kder, _ := x509.MarshalECPrivateKey(key)
	certFile, keyFile = filepath.Join(dir, "c.pem"), filepath.Join(dir, "k.pem")
	os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
	os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kder}), 0o600)
	return
}

func TestInstallCertificateFiles(t *testing.T) {
	t.Parallel()
	f := newFakeSystem(t)
	cert, key := writeCertPair(t, t.TempDir())
	if err := f.install(InstallOptions{Cert: cert}); err == nil {
		t.Fatal("--cert without --key accepted")
	}
	if err := f.install(InstallOptions{Cert: cert, Key: "/nonexistent.pem"}); err == nil {
		t.Fatal("unreadable key accepted")
	}
	if err := f.install(InstallOptions{Cert: cert, Key: key}); err != nil {
		t.Fatal(err)
	}
	db, _ := OpenDB(filepath.Join(f.data, "var", "meta.db"), false)
	defer db.Close()
	if MetaString(db, "cert") != cert || MetaString(db, "key") != key {
		t.Fatal("cert paths not stored")
	}
	if strings.Contains(f.out.String(), "fingerprint:") || !strings.Contains(f.out.String(), "without --fingerprint") {
		t.Fatalf("output:\n%s", f.out.String())
	}
	if _, err := os.Stat(filepath.Join(f.data, "var", "tls")); err == nil {
		t.Fatal("self-signed certificate created in certificate mode")
	}
	// A later install without flags keeps the mode.
	if err := f.install(InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	if MetaString(db, "cert") != cert {
		t.Fatal("mode lost")
	}
}

func TestInstallRejectsUnsafeDataPath(t *testing.T) {
	t.Parallel()
	f := newFakeSystem(t)
	for _, p := range []string{"relative/dir", "/mnt/with space", "/mnt/$(x)"} {
		if err := f.in.Install(InstallOptions{Data: p}); err == nil {
			t.Errorf("%q accepted", p)
		}
	}
}

func TestAdminPassword(t *testing.T) {
	t.Parallel()
	f := newFakeSystem(t)
	if err := f.install(InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	f.cmds, f.out = nil, bytes.Buffer{}
	if err := f.in.AdminPassword(f.data); err != nil {
		t.Fatal(err)
	}
	pw := regexp.MustCompile(`: ([A-Z2-7]{5}(?:-[A-Z2-7]{5}){3})\n`).FindStringSubmatch(f.out.String())
	if pw == nil {
		t.Fatalf("no password in output:\n%s", f.out.String())
	}
	if len(f.cmds) != 1 || f.cmds[0] != "/etc/init.d/kaze-sync restart" {
		t.Fatalf("commands %v", f.cmds)
	}
	// The server accepts it; a second call replaces it.
	s, err := New(f.data, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if !s.checkAdminPassword(pw[1]) || s.checkAdminPassword("AAAAA-AAAAA-AAAAA-AAAAA") {
		t.Fatal("password check")
	}
	f.out.Reset()
	f.in.AdminPassword(f.data)
	if s.checkAdminPassword(pw[1]) {
		t.Fatal("old password still valid")
	}
}

func TestRunFailsWithoutDatabase(t *testing.T) {
	t.Parallel()
	if _, err := New(t.TempDir(), nil); err == nil {
		t.Fatal("New succeeded on an empty directory")
	}
	if err := Run(t.Context(), t.TempDir()); err == nil {
		t.Fatal("Run succeeded on an empty directory")
	}
}

// startRun installs with a free port and starts Run on it, and returns the address and a function that stops Run and
// returns its error. Another test may take the port between picking and listening: then Run fails at once and the
// whole step is tried again with another port.
func startRun(t *testing.T, f *fakeSystem, opts InstallOptions) (addr string, stop func() error) {
	t.Helper()
	for try := 0; try < 10; try++ {
		ln, _ := net.Listen("tcp", "127.0.0.1:0")
		addr = ln.Addr().String()
		ln.Close()
		opts.Listen = addr
		if err := f.install(opts); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- Run(ctx, f.data) }()
		for { // serving once a TLS handshake succeeds; an early return of Run is a failed start
			select {
			case err := <-done:
				cancel()
				if err == nil || !strings.Contains(err.Error(), "address already in use") {
					t.Fatalf("Run returned at once: %v", err)
				}
			case <-time.After(5 * time.Millisecond):
				if conn, err := tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true}); err == nil {
					conn.Close()
					return addr, func() error {
						cancel()
						select {
						case err := <-done:
							return err
						case <-time.After(5 * time.Second):
							return errors.New("Run did not stop")
						}
					}
				}
				continue
			}
			break
		}
	}
	t.Fatal("no free port for Run")
	return
}

func TestRunServesTLSAndStops(t *testing.T) {
	t.Parallel()
	f := newFakeSystem(t)
	_, stop := startRun(t, f, InstallOptions{})
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // Run's loops may still be closing their files when it returns; TempDir removal must not race them
}

// Installing again over data from an older version migrates every database and hands what root
// restored from a backup (design 9.4) to the service user: databases and block directories, not block files.
func TestInstallUpgradesDatabasesAndFixesOwnership(t *testing.T) {
	t.Parallel()
	f := newFakeSystem(t)
	if err := f.install(InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(f.data, "var")
	// A folder database of the previous schema, as a backup holds it, and a block below two directories.
	db, _ := OpenDB(filepath.Join(state, "meta.db"), false)
	db.Exec(`INSERT INTO folders(id, name, rules) VALUES(1, 'docs', '')`)
	db.Close()
	os.MkdirAll(filepath.Join(state, "folders"), 0o700)
	old, _ := OpenDB(FolderDBPath(state, 1), true)
	if _, err := old.Exec(folderMigrations[0]); err != nil {
		t.Fatal(err)
	}
	SetMeta(old, "schema_version", 1)
	old.Close()
	blob := filepath.Join(state, "blobs", "ab", "cd", strings.Repeat("ab", 32))
	os.MkdirAll(filepath.Dir(blob), 0o755)
	os.WriteFile(blob, []byte("x"), 0o444)

	f.chowned = nil
	if err := f.install(InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	fdb, _ := OpenDB(FolderDBPath(state, 1), false)
	defer fdb.Close()
	if v, _ := schemaVersion(fdb); v != FolderSchemaVersion {
		t.Fatalf("folder schema %d after install, want %d", v, FolderSchemaVersion)
	}
	if b := backupsOf(state, "folder-1"); len(b) != 1 || !strings.Contains(b[0], "folder-1-v1-") {
		t.Fatalf("install did not back up the old folder database: %v", b)
	}
	owned := map[string]bool{}
	for _, p := range f.chowned {
		owned[p] = true
	}
	for _, p := range []string{filepath.Join(state, "folders"), FolderDBPath(state, 1), filepath.Dir(blob), filepath.Join(state, "blobs", "ab")} {
		if !owned[p] {
			t.Errorf("%s not handed to the service user", p)
		}
	}
	// The service refreshes the mtime of a block it reuses (os.Chtimes needs the owner): blocks made before the
	// install by another user must be handed over as well, else every commit that reuses one fails (unfreeze 11-08).
	if !owned[blob] || f.owners[blob] != 32768 {
		t.Error("block files are not handed to the service user")
	}
}

// root hands var/ to the service user, which can plant symbolic links there: the real Chown must not follow
// them (a dangling link would fail with os.Chown), and a link in place of blobs/ stops the install.
func TestInstallDoesNotFollowSymbolicLinks(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	link := filepath.Join(dir, "link")
	os.Symlink(filepath.Join(dir, "nowhere"), link)
	if err := NewInstaller().Chown(link, os.Getuid(), os.Getgid()); err != nil {
		t.Fatalf("Chown follows the link: %v", err)
	}

	f := newFakeSystem(t)
	if err := f.install(InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(dir, "victim")
	os.Mkdir(victim, 0o700)
	blobs := filepath.Join(f.data, "var", "blobs")
	os.RemoveAll(blobs)
	os.Symlink(victim, blobs)
	if err := f.install(InstallOptions{}); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("install over a linked blobs directory: %v", err)
	}
	if entries, _ := os.ReadDir(victim); len(entries) != 0 {
		t.Fatalf("the link target was written to: %v", entries)
	}
}

// openDirs makes dir and the temporary parent that t.TempDir created (both 0700) enterable by everyone, so
// that the permission bits of the files in it decide what the service user can read.
func openDirs(t *testing.T, dir string) {
	t.Helper()
	for _, d := range []string{dir, filepath.Dir(dir)} {
		if err := os.Chmod(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// otherUID is an id that owns none of the files the test just made.
func otherUID(t *testing.T, path string) int {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	uid, _, ok := fileOwner(fi)
	if !ok {
		t.Skip("file owners are not known on this platform")
	}
	return uid + 1000
}

func TestCertProblems(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	openDirs(t, dir)
	_, key := writeCertPair(t, dir)
	uid := otherUID(t, key)
	fi, _ := os.Stat(key)
	_, gid, _ := fileOwner(fi)

	// Unreadable: key mode 0600 and the account is neither owner nor in the group.
	ps := certProblems(key, uid, []int{uid})
	if len(ps) != 1 || ps[0].path != key || ps[0].isDir || ps[0].missing || ps[0].mode != 0o600 {
		t.Fatalf("0600 key: %+v", ps)
	}
	// Readable by group (also a supplementary one) or by everyone.
	if err := os.Chmod(key, 0o640); err != nil {
		t.Fatal(err)
	}
	if ps := certProblems(key, uid, []int{uid}); len(ps) != 1 {
		t.Fatalf("0640 key, other group: %+v", ps)
	}
	if ps := certProblems(key, uid, []int{uid, gid}); len(ps) != 0 {
		t.Fatalf("0640 key, member of the group: %+v", ps)
	}
	os.Chmod(key, 0o644)
	if ps := certProblems(key, uid, []int{uid}); len(ps) != 0 {
		t.Fatalf("0644 key: %+v", ps)
	}
	// The owner's bits apply to the owner alone: mode 0044 locks the owner out even though others may read.
	os.Chmod(key, 0o044)
	if uid-1000 != 0 { // root (uid 0) may read anything, so the owner check needs an owner that is not root
		if ps := certProblems(key, uid-1000, nil); len(ps) != 1 {
			t.Fatalf("owner with 0044: %+v", ps)
		}
	}
	os.Chmod(key, 0o644)
	// A directory above the file without search permission.
	sub := filepath.Join(dir, "private")
	os.Mkdir(sub, 0o700)
	moved := filepath.Join(sub, "k.pem")
	os.Rename(key, moved)
	ps = certProblems(moved, uid, []int{uid})
	if len(ps) != 1 || ps[0].path != sub || !ps[0].isDir || ps[0].mode != 0o700 {
		t.Fatalf("private directory: %+v", ps)
	}
	// A symbolic link is followed: the problem lies where it points.
	link := filepath.Join(dir, "link.pem")
	if err := os.Symlink(moved, link); err != nil {
		t.Fatal(err)
	}
	if ps := certProblems(link, uid, []int{uid}); len(ps) != 1 || ps[0].path != sub {
		t.Fatalf("link into the private directory: %+v", ps)
	}
	// Missing file.
	gone := filepath.Join(dir, "gone.pem")
	if ps := certProblems(gone, uid, nil); len(ps) != 1 || !ps[0].missing || ps[0].path != gone {
		t.Fatalf("missing file: %+v", ps)
	}
	// The service user root is never refused.
	if ps := certProblems(moved, 0, nil); len(ps) != 0 {
		t.Fatalf("root: %+v", ps)
	}
}

func TestInstallWarnsWhenServiceUserCannotReadCertificate(t *testing.T) {
	t.Parallel()
	f := newFakeSystem(t)
	dir := t.TempDir()
	openDirs(t, dir)
	cert, key := writeCertPair(t, dir) // key is 0600 and owned by the test user, not by the fake service user
	if _, _, ok := func() (int, int, bool) { fi, _ := os.Stat(key); return fileOwner(fi) }(); !ok {
		t.Skip("file owners are not known on this platform")
	}

	// Unreadable key: a warning that names the file, the service user and the fix; the installation goes on.
	if err := f.install(InstallOptions{Cert: cert, Key: key}); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	for _, want := range []string{"warning: the service user kaze-sync cannot read the private key file " + key,
		"chgrp kaze-sync " + key + " && chmod 640 " + key, "permission denied", "then restart the service with: /etc/init.d/kaze-sync restart"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "certificate file "+cert) || !strings.Contains(out, "installed in") {
		t.Fatalf("certificate is readable and the install must finish:\n%s", out)
	}
	if !f.hasCmd("/etc/init.d/kaze-sync restart") {
		t.Fatal("the warning stopped the installation")
	}

	// Readable by the service user's group: no warning, also on a repeated install.
	fi, _ := os.Stat(key)
	_, gid, _ := fileOwner(fi)
	f.in.Groups = func(string) []int { return []int{gid} }
	os.Chmod(key, 0o640)
	f.out.Reset()
	if err := f.install(InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.out.String(), "warning") {
		t.Fatalf("readable key:\n%s", f.out.String())
	}

	// The stored file has disappeared: a repeated install says so and still succeeds.
	os.Remove(cert)
	f.out.Reset()
	if err := f.install(InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	if want := "warning: the certificate file " + cert + " does not exist"; !strings.Contains(f.out.String(), want) {
		t.Fatalf("missing %q in:\n%s", want, f.out.String())
	}
}

func TestInstallWarnsAboutClosedDirectory(t *testing.T) {
	t.Parallel()
	f := newFakeSystem(t)
	dir := t.TempDir()
	openDirs(t, dir)
	cert, key := writeCertPair(t, dir)
	os.Chmod(key, 0o644)
	closed := filepath.Join(dir, "closed")
	os.Mkdir(closed, 0o700)
	for _, p := range []string{cert, key} {
		os.Rename(p, filepath.Join(closed, filepath.Base(p)))
	}
	if err := f.install(InstallOptions{Cert: filepath.Join(closed, "c.pem"), Key: filepath.Join(closed, "k.pem")}); err != nil {
		t.Fatal(err)
	}
	if want := "cannot enter the directory " + closed; !strings.Contains(f.out.String(), want) ||
		!strings.Contains(f.out.String(), "chgrp kaze-sync "+closed+" && chmod 750 "+closed) {
		t.Fatalf("missing %q in:\n%s", want, f.out.String())
	}
}

func TestInstallWithoutCertificateFilesDoesNotWarn(t *testing.T) {
	t.Parallel()
	f := newFakeSystem(t)
	if err := f.install(InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.out.String(), "warning") {
		t.Fatalf("self-signed install:\n%s", f.out.String())
	}
}

func TestInstallUsesInstalledService(t *testing.T) {
	for _, svc := range []*service{&procd, &systemd, &openrc} {
		t.Run(svc.probe, func(t *testing.T) {
			f := newFakeSystem(t)
			f.useManager(svc)
			err := f.in.Install(InstallOptions{})
			if err == nil || !strings.Contains(err.Error(), "specify --data") || len(f.cmds) != 0 {
				t.Fatalf("missing service: %v, commands %v", err, f.cmds)
			}
			if err := f.install(InstallOptions{WAN: svc == &procd, Listen: ":41873"}); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f.in.Self, []byte("upgrade"), 0o755); err != nil {
				t.Fatal(err)
			}
			f.cmds = nil
			if err := f.in.Install(InstallOptions{}); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(filepath.Join(f.data, binName))
			if err != nil || string(b) != "upgrade" || f.hasCmd("uci ") || !f.hasCmd("restart") {
				t.Fatalf("upgrade: binary %q, error %v, commands %v", b, err, f.cmds)
			}
			db, err := OpenDB(filepath.Join(f.data, VarDir, DBFile), false)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if listen := MetaString(db, "listen"); listen != ":41873" {
				t.Fatalf("existing listen address changed to %s", listen)
			}
		})
	}
}

func TestInstallRefusesToReplaceNewerBinary(t *testing.T) {
	for _, dataProvided := range []bool{false, true} {
		t.Run(strconv.FormatBool(dataProvided), func(t *testing.T) {
			f := newFakeSystem(t)
			if err := f.install(InstallOptions{}); err != nil {
				t.Fatal(err)
			}
			f.in.InstalledVersion = func(string) (string, error) { return "999.0.0", nil }
			if err := os.WriteFile(f.in.Self, []byte("older binary"), 0o755); err != nil {
				t.Fatal(err)
			}
			f.cmds = nil
			o := InstallOptions{}
			if dataProvided {
				o.Data = f.data
			}
			err := f.in.Install(o)
			if err == nil || !strings.Contains(err.Error(), "refusing to downgrade") {
				t.Fatalf("downgrade: %v", err)
			}
			b, err := os.ReadFile(filepath.Join(f.data, binName))
			if err != nil || string(b) != "binary v1" || len(f.cmds) != 0 {
				t.Fatalf("changed installation: binary %q, error %v, commands %v", b, err, f.cmds)
			}
		})
	}
}

// The first release (v0.1.0) has no --version: when the installed binary runs but gives no version, install treats it as
// older than 0.2.0 and upgrades; any other failure to read the version still stops the install with its message.
func TestInstallUpgradesBinaryThatAnswersNoVersion(t *testing.T) {
	f := newFakeSystem(t)
	if err := f.install(InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	f.in.InstalledVersion = func(string) (string, error) {
		return "", fmt.Errorf("exit status 2: %w", errVersionUnanswered)
	}
	if err := os.WriteFile(f.in.Self, []byte("binary v2"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := f.install(InstallOptions{}); err != nil {
		t.Fatalf("upgrade of a binary without --version: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(f.data, binName)); string(b) != "binary v2" {
		t.Fatalf("binary not upgraded: %q", b)
	}
}

func TestInstallStopsWhenInstalledVersionCannotBeRead(t *testing.T) {
	f := newFakeSystem(t)
	if err := f.install(InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	f.in.InstalledVersion = func(string) (string, error) {
		return "", errors.New("installed kaze-syncd must be a root-owned regular file writable only by root")
	}
	if err := os.WriteFile(f.in.Self, []byte("binary v2"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := f.install(InstallOptions{})
	if err == nil || !strings.Contains(err.Error(), "cannot read installed kaze-syncd version") {
		t.Fatalf("unreadable version: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(f.data, binName)); string(b) != "binary v1" {
		t.Fatalf("changed installation: %q", b)
	}
}

func TestInstallRequiresExistingDatabaseWhenDataInferred(t *testing.T) {
	f := newFakeSystem(t)
	if err := f.install(InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	dbFile := filepath.Join(f.data, VarDir, DBFile)
	if err := os.Remove(dbFile); err != nil {
		t.Fatal(err)
	}
	if err := f.in.Install(InstallOptions{}); err == nil {
		t.Fatal("upgrade recreated missing database")
	}
	if _, err := os.Stat(dbFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("database path after failed upgrade: %v", err)
	}
}
