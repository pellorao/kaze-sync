# Documents and Web UI text

Read before writing or changing a document, a Web UI text (`internal/server/i18n/*.json`) or a translation.

## Where rules live

A rule for agents lives only in `AGENTS.md` or `docs/agents/`, never in the design, plan, operations, README or manual documents; move a rule you find there into a rule document.

## Language

- The other documents in `docs/` (`design.md`, `plan.md`, `operations.md`, `i18n-glossary.md` and so on; not `docs/agents/` or `docs/manuals/`) are Simplified Chinese with ASCII punctuation, consistent with the existing documents. They get no English version.
- Code comments are English.
- Agent rule documents (`AGENTS.md` and `docs/agents/`) are English.

## User documents

The root `README.md`, `README.zh-CN.md`, `CHANGELOG.md`, `RELEASE-NOTES.md` and the documents under `docs/manuals/` are for end users. Each has one English and one Simplified Chinese version, English by default: `X.md` is English and `X.zh-CN.md` is Simplified Chinese. Below the main title of each, a link switches to the other language. Keep the two in sync: when one is changed, change the other in the same commit. The Chinese version does not mix in English sentences (commands, paths, identifiers and the original text on the Web UI are excepted).

## Web UI text

Before adding or changing dictionary text, look the concept up in `docs/i18n-glossary.md`; translate a concept that is not in the table, then add it to the table.

- Keep the placeholder `{name}` as is: do not translate it or change its case. A translation may change the order of the placeholders.
- Keep the inline markers `<code>`, `<b>`, `<a>` as is; their number and kinds match the base text.
- English uses sentence case: capitalise the first word of a sentence (Sentence case for buttons and headings) and end without a full stop, except for full-sentence descriptions. For an English plural, write the form for a count of 1 as the `.1` variant.
- Simplified and Traditional Chinese keep ASCII punctuation (comma `,`, colon `:`, brackets `( )`), consistent with the other documents. Japanese sentences use `。` and `、`; Korean uses `.` and `,`. Brackets and colons are ASCII in all five languages, with one space after the colon (after a colon inside a Japanese sentence too).
- Leave one space between CJK characters and half-width digits, letters or placeholders (`{n} 个文件`). Korean measure words that follow a number (`파일 {n}개`) take no space, following their own convention.
- The time format `2026-11-03 22:48:27` is the same in all languages (design 4.7); do not translate or rewrite it.
- Do not translate paths, commands, device names, file names, or the English system messages that devices report.
