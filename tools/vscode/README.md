# Blaise for VS Code

Colours for [Blaise](https://github.com/LituDev/blaise) source: `.blz`, `.api.blz`,
`.test.blz` and `.contract` files. It also knows the brackets, the comments and the
indentation. It runs no code and needs nothing else.

It has no colours of its own: it says what each word is, with the usual TextMate
names, and your theme does the rest.

## Try it without installing

From the root of the repository:

```bash
code --extensionDevelopmentPath="$PWD/tools/vscode" examples/ratelimit
```

A second window opens, and only that one has the extension. If a word has the
wrong colour, `Developer: Inspect Editor Tokens and Scopes` in the command palette
says what the extension took it for.

If there is no `code` command, `Shell Command: Install 'code' command in PATH` in
the command palette makes it.

## Install

Run `Developer: Install Extension from Location...` in the command palette and
choose the folder `tools/vscode`.

## What it cannot know

A grammar of this kind sees the text of a file and not its declarations:

- A variant alone, as in `e == Empty`, has the colour of a type.
- A module is known by what follows it: a type, a constant or a call. In
  `tally.sum` outside of `reads` and `writes`, `tally` looks like a variable. So it
  does before a function named like a method of the language, as in `os.read(...)`.
- A constant is known by its capitals: `LIMIT` is one, `P1` looks like a type.

## Changing it

`syntaxes/blaise.tmLanguage.json` is written by hand. The regular expressions keep
to what means the same in Oniguruma, which VS Code uses, and in JavaScript.
`tools/vscode_test.go` compares its words with those of the compiler:

```bash
go test ./editors
```
