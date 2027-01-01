# Changelog

## v1.2.4

**Fixes**

- Labels in a segment get the address of the segment set by `.segmentdef` or `.segment`. Instructions that use a label in a virtual zero page segment count as two bytes, so branches across them are no longer reported as out of range. Thanks to [@lassem](https://github.com/lassem) for finding and fixing this
- `!+` and `!-` mean the next and the previous label in the source, as in Kick Assembler, and no longer go by the address. Code placed below earlier code, with `*=` or in a segment, no longer reports a branch distance of several thousand bytes
- The zero page hint is only shown for addresses written as a number, no longer for labels and constants

## v1.2.3

**Fixes**

- Diagnostics of an imported file are no longer shown in the file that imports it: style hints, names defined twice, members of an `.enum` and unclosed `#if` blocks. Thanks to [@lassem](https://github.com/lassem) for finding this and fixing most of it
- `#undef` of a symbol that is not defined is no longer reported, Kick Assembler accepts it

**Tests**

- `run-regression-tests.sh` runs all test suites

## v1.2.2

**Fixes**

- Positions count UTF-16 code units, as the protocol asks for, instead of bytes. Behind an umlaut or an emoji in the same line, hover, completion, go to definition, references, diagnostics, document symbols and highlighting were off by one or more characters
- Completion works behind a block comment, e.g. `/* note */ ld`, and after a `;` in `.for (...)`. Inside a block comment that spans several lines nothing is offered any more
- Find references no longer lists names in comments and strings, neither for multi labels nor for other symbols
- A symbol used behind a block comment that contains `//` or `;` is no longer reported as unused
- The range check of `.byte` and `.word` covers every value: behind a label, in front of a block comment, after a `';'` and inside one line blocks. The warning points at the value, also on indented lines
- An `else` behind a one line block, e.g. `.if (X) { nop } else { .byte 1 }`, is read as such and no longer as part of the instruction in front of it
- Formatting keeps `.for (var i=0; i<5; i++)` and `/* a // b */ lda #1` together, leaves the lines inside a block comment as they are and indents the block behind `} else {`. A block comment at the end of a line is aligned like any other comment
- A block in braces is a scope of its own, as in Kick Assembler: `a: { loop: ... }` and `b: { loop: ... }` no longer report "Symbol 'loop' already defined in this scope". This also covers unnamed blocks, `else` and `.while`, and `.var` and `.const` inside of them. The blocks of `.pseudopc`, `.zp`, `.define` and `.modify` share the surrounding scope ([#2](https://github.com/cybersorcerer/kickass_ls/issues/2))
- Hover, go to definition, find references and highlighting follow these scopes. Qualified names such as `a.loop` work, also for namespaces, and so do names local to a macro, function or namespace
- A forward branch to a label inside a `.namespace` is no longer reported as an undefined symbol
- `i++` and `i--` at the end of a line, e.g. `.eval i++`, no longer report "Unexpected token" for whatever follows
- Valid syntax is no longer reported as an error. This was checked against Kick Assembler 5.25 with over 200 small programs and its own examples, which are free of errors now:
  - Pseudocommands without arguments, with empty ones, with `,x`, `,y` or `(zp),y`, and without blanks as in `mov a:b`. A parameter the body checks with `getType()` may be missing
  - A single statement behind `.if`, `else`, `.for` and `.while`, e.g. `.if (DEBUG) rts`
  - `*=$3c00 "Name" virtual`, `.struct`, lists such as `.fill 3, [1, 2, 3]`, the parameters in brackets of `.segmentdef`, `.segment`, `.file` and `.disk`, several values for `.assert` and `.errorif`, and `+=`, `-=`, `*=`, `/=`
  - Names in the root scope such as `@label:` and `.macro @name()`, addressing mode extensions such as `jmp.abs label`, and characters such as `'\n'`
  - `i&7`. The `&7` was read as an octal number, which Kick Assembler does not have
  - The same name for a label, a function, a macro and a pseudocommand, functions that differ in the number of parameters, and the same name in different branches of `#if`
- The blocks of `.if` and `.for` are scopes of their own as well
- A missing `#importif` file is a warning, as the condition is not evaluated
- Code behind `.if (...) rts`, `#else`, `#endif` or `.segment` is no longer reported as unreachable
- `--warn-unused-labels=false` switches the warnings about unused symbols off. The flag had no effect before
- The Windows installer works: it no longer mixes its messages into the download address, runs in Windows PowerShell 5.1 when started from the archive, and puts the data files in `%USERPROFILE%\.config\kickass_ls`, where the server reads them

## v1.2.1

**Fixes**

- Constants and labels whose only use is a value of a data directive, e.g. `.byte COLOR` or `.word TABLE`, are no longer reported as unused
- Completion works after a string that contains `//` or `;`, e.g. `.text "http://x" + `. It took the rest of the line for a comment
- `* = $2000` sets the program counter like `*= $2000`. With a space it was read as a multiplication after a line with a value, which reported "Unexpected token '=' in expression", and otherwise left the address unchanged

## v1.2.0

`c64memory.json` has a new `areas` section. Install the data files of this release together with the binary.

**Fixes**

- Find references with `includeDeclaration: false` always came back empty: the filter read the positions as a different number type than they were stored as and threw every reference away
- The hover of a register listed its bit fields in a different order on every request, and of a longer value list it showed a random eight: `$D020` offered different colours each time. Both are sorted by number now
- The magic number hint for `$FCE2` (64738, the reset entry) named the address `$FCEA`

**Source of Truth**

- The I/O, stack and KERNAL ROM ranges behind the memory layout checks moved from the code into the `areas` section of `c64memory.json`. A `c64memory.json` without it switches those checks off and says so in the log
- The magic number hint names any address `c64memory.json` lists, e.g. `$D011` → "VIC Control Register 1", instead of a fixed table of seven addresses in the code

**Responsiveness**

- A document waits for analysis at most once. Typing fast analyses the latest text once instead of every keystroke in turn, and a full queue no longer starts a second analysis next to the worker

**Internals**

- Every LSP method has its own handler with typed params and results instead of one 800 line switch over untyped maps. Completion items no longer carry empty `detail` and `documentation` fields
- The test client has a `-snapshot` mode: it sends the same requests to every `.asm` file below `-root` and writes the answers, so two server builds can be compared request by request

## v1.1.1

- Go to definition on a symbol from an imported file jumped to that line in the **current** file instead of the file the symbol is declared in. The position was right, the document was not
- Find references searched only the open buffer, so uses in other files of the same translation unit were missing — including the declaration itself
- With references now spanning files, the filter for `includeDeclaration: false` compares the document as well; the same line and column in a different file is a different place

## v1.1.0

Correctness release. Every fix below is covered by a test that fails without it.

**Expression grammar** — completed against the Kick Assembler manual (tables 4.4, 5.1, 5.2 and section 4.5)

- Added the missing operators: `~`, `!`, `&&`, `||`, `==`, `!=`, `<=`, `>=` and the conditional operator `? :`
- `& | ^ << >>` now have precedence and are parsed as infix operators instead of ending the expression
- Hard parentheses `[ ]` are supported as grouping
- Soft parentheses are kept in the syntax tree, so `jmp ($1000)` (indirect) and `jmp $1000` (absolute) are told apart; the page-boundary warning no longer fires on absolute jumps
- `#if` and `#elif` take a full boolean expression, not just a single symbol

**Formatting**

- Fixed source corruption: `//` and `;` inside string literals were treated as comments, so `.text "a // b"` was split apart and padded with alignment whitespace
- Fixed a newline being appended on every run, which grew the file with each save

**Diagnostics and analysis**

- Instruction lengths now come from `mnemonic.json` instead of a hardcoded list. Branches counted three bytes instead of two and `TAX` was missing entirely, which made branch distance warnings unreliable
- `.byte` and `.word` lists advance the program counter by their number of values, `.text` by the length of its string
- `.for` loop bodies are counted once per loop instead of once per nesting level plus a whole document rescan
- Expression evaluation distinguishes the value `-1` from "cannot evaluate", so `.const OFFSET = 0-1` and `.byte -1` work
- A repeated `.namespace` continues the existing namespace instead of reporting a duplicate symbol (manual 9.3)
- Preprocessor statements terminate a statement, so an instruction no longer swallows the following `#endif`
- Comments between enum members are allowed
- Zero page hints, memory write detection and the Branch/Jump/Return classification are read from `mnemonic.json`, directive reachability from `kickass.json`. The hardcoded lists they replaced had drifted: the illegal opcode list named 18 of 46, and the directive list contained `.data`, `.byt` and `.tx`, which Kick Assembler does not have, while its real short forms `.by`, `.te` and `.dw` were reported as unreachable

**Cross-file symbols**

- `#import` is followed: a file is analysed together with everything it imports, as one translation unit, the way the assembler sees it. Symbols defined in an imported file are known to the importer, so a shared constants file no longer reports every entry as unused
- The workspace folder is scanned on startup to find out which file imports which; a file nobody imports is its own unit, so opening a single file without a folder behaves exactly as before
- Import paths resolve relative to the importing file, with a fallback to any known file of the same name
- Import cycles and missing imported files are reported on the `#import` line; `#importonce` is honoured
- `#importif` parses its condition instead of mistaking it for the filename; the import is always followed so the symbols behind it stay known

**Symbols, hover and completion**

- `.label NAME = value` and enum members without an explicit value define symbols again, so hover and go-to-definition work on them
- Hover works on symbols used as immediate operands (`lda #MYCONST`)
- Namespace scopes now have a valid range, so completion inside a namespace sees its own symbols
- Operands starting with `X` or `Y` lost their first letter: `lda #YELLOW` looked up a symbol named `ELLOW`
- Function, macro and pseudocommand parameters are symbols now, so hover and go-to-definition work on them
- Hover and go-to-definition resolve from the innermost scope around the cursor instead of the file scope, which is what makes namespace- and body-local symbols reachable
- An unterminated block comment no longer leaves its last character outside the token
- Semantic highlighting no longer falls back to "variable" for every identifier when the document had not been analysed yet
- Built-in functions and constants are loaded from `kickass.json` again; the loader was reading keys that do not exist in the file

**Semantic highlighting**

- Token modifiers are sent as a bit set as the protocol requires, instead of an index into the legend
- Fixed a column drift after `&`, `%`, `$` and `'` that shifted every following token on the line
- The new operators are highlighted

**Configuration**

- New `--config-dir` flag names the directory holding `kickass.json`, `mnemonic.json` and `c64memory.json`. Without it the server still reads `~/.config/kickass_ls`, but a packaged install can now point at the data files shipped next to the binary instead of refusing to start
- The accepted values of `.encoding` moved into `kickass.json` and are both validated and offered as completions from there. The list in the code had seven entries, two of which the assembler does not accept

**Robustness**

- Writes to the client are serialized; the analysis worker and the main loop shared an unsynchronized writer
- A malformed range formatting request no longer panics the server
- A failed response no longer ends the session
- Fixed an out of range read in signature help when the cursor sits at the end of a line

**Tests**

- Added the first Go unit tests: 326 cases covering the lexer, parser, formatter, expression evaluation, program counter arithmetic and the tables loaded from the JSON files. `make test` and `make test-race`
- The integration test runner now enforces `maxErrors`, `minWarnings`, `maxWarnings`, `minDiagnostics` and `maxDiagnostics`, none of which existed as fields, so suites using them passed no matter what the server returned. Added `forbiddenDiagnostics` for asserting that a diagnostic is absent
- Baseline test fixtures corrected to valid Kick Assembler (`.enum` takes no name, conditional assembly uses `#if`/`#endif`/`#undef`)

## v1.0.7

- Fixed double prefix characters (`.`, `$`, `#`) appearing in completions when selecting from the completion menu in VSCode and Neovim — completions now use LSP `textEdit` with an explicit replacement range instead of `insertText`
- Changed default indent size from 4 to 8 spaces (classic 6502 convention)

## v1.0.6

- Added Kick Assembler preprocessor statements (`#import`, `#importif`, `#importonce`, `#define`, `#undef`, `#if`, `#elif`, `#else`, `#endif`) to completions, hover, and diagnostics
- Fixed completion triggering inside comments (completions are now suppressed in comment context)
- Added `--version` / `-v` flag
- Fixed zombie process issue in test client

## v1.0.5

- Added document formatting support with configurable comment alignment, indentation, and column layout
- Suppress completions inside comments
