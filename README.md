# Kick Assembler Language Server

A Language Server Protocol (LSP) implementation for Kick Assembler, providing modern IDE features for 6502/6510 assembly development on Commodore 64.

Current version: v1.1.0

While the server has been extensively tested on macOS, installation and functionality on Windows and Linux have not been thoroughly tested yet. Your feedback and bug reports are greatly appreciated!

Made with love for the retro computing community.

## Changelog

### v1.2.2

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

### v1.2.1

**Fixes**

- Constants and labels whose only use is a value of a data directive, e.g. `.byte COLOR` or `.word TABLE`, are no longer reported as unused
- Completion works after a string that contains `//` or `;`, e.g. `.text "http://x" + `. It took the rest of the line for a comment
- `* = $2000` sets the program counter like `*= $2000`. With a space it was read as a multiplication after a line with a value, which reported "Unexpected token '=' in expression", and otherwise left the address unchanged

### v1.2.0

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

### v1.1.1

- Go to definition on a symbol from an imported file jumped to that line in the **current** file instead of the file the symbol is declared in. The position was right, the document was not
- Find references searched only the open buffer, so uses in other files of the same translation unit were missing — including the declaration itself
- With references now spanning files, the filter for `includeDeclaration: false` compares the document as well; the same line and column in a different file is a different place

### v1.1.0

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

### v1.0.7

- Fixed double prefix characters (`.`, `$`, `#`) appearing in completions when selecting from the completion menu in VSCode and Neovim — completions now use LSP `textEdit` with an explicit replacement range instead of `insertText`
- Changed default indent size from 4 to 8 spaces (classic 6502 convention)

### v1.0.6

- Added Kick Assembler preprocessor statements (`#import`, `#importif`, `#importonce`, `#define`, `#undef`, `#if`, `#elif`, `#else`, `#endif`) to completions, hover, and diagnostics
- Fixed completion triggering inside comments (completions are now suppressed in comment context)
- Added `--version` / `-v` flag
- Fixed zombie process issue in test client

### v1.0.5

- Added document formatting support with configurable comment alignment, indentation, and column layout
- Suppress completions inside comments

## Table of Contents

- [Kick Assembler Language Server](#kick-assembler-language-server)
	- [Table of Contents](#table-of-contents)
	- [Features](#features)
	- [Installation](#installation)
		- [Quick Install (Recommended)](#quick-install-recommended)
		- [Manual Installation](#manual-installation)
		- [Building from Source](#building-from-source)
	- [Editor Configuration](#editor-configuration)
		- [Neovim](#neovim)
		- [Visual Studio Code](#visual-studio-code)
		- [Other LSP-Compatible Editors](#other-lsp-compatible-editors)
	- [Language Features](#language-features)
		- [Diagnostics](#diagnostics)
		- [Code Completion](#code-completion)
		- [Hover Information](#hover-information)
		- [Go to Definition](#go-to-definition)
		- [Document Symbols](#document-symbols)
		- [Document Formatting](#document-formatting)
		- [Semantic Highlighting](#semantic-highlighting)
	- [Project Structure](#project-structure)
	- [Development](#development)
		- [Prerequisites](#prerequisites)
		- [Building](#building)
		- [Testing](#testing)
	- [Server Configuration](#server-configuration)
		- [Configuration Profiles](#configuration-profiles)
		- [Available Settings](#available-settings)
			- [General Analysis](#general-analysis)
			- [6502-Specific Features](#6502-specific-features)
				- [Zero Page Optimization](#zero-page-optimization)
				- [Branch Distance Validation](#branch-distance-validation)
				- [Illegal Opcode Detection](#illegal-opcode-detection)
			- [Hardware Bug Detection](#hardware-bug-detection)
			- [Memory Layout Analysis](#memory-layout-analysis)
			- [Code Quality Features](#code-quality-features)
				- [Magic Number Detection](#magic-number-detection)
				- [Dead Code Detection](#dead-code-detection)
				- [Style Guide Enforcement](#style-guide-enforcement)
			- [Formatting Options](#formatting-options)
		- [Configuration Examples](#configuration-examples)
			- [Neovim (nvim-lspconfig)](#neovim-nvim-lspconfig)
			- [Minimal Profile (Only Critical Errors)](#minimal-profile-only-critical-errors)
			- [Legacy Code Profile (Less Strict)](#legacy-code-profile-less-strict)
		- [Project-Specific Configuration](#project-specific-configuration)
		- [Command-Line Flags](#command-line-flags)
	- [Configuration Files](#configuration-files)
		- [kickass.json](#kickassjson)
		- [mnemonic.json](#mnemonicjson)
		- [c64memory.json](#c64memoryjson)
	- [Contributing](#contributing)
	- [License](#license)
	- [Support](#support)

## Features

The Kick Assembler Language Server provides comprehensive language support for 6502/6510 assembly programming with Kick Assembler syntax:

- **Context-aware parsing** - Deep understanding of Kick Assembler directives, preprocessor statements, macros, functions, and namespaces
- **Real-time diagnostics** - Instant feedback on syntax errors, invalid mnemonics, addressing mode violations, and preprocessor block matching
- **Intelligent completion** - Context-sensitive suggestions for mnemonics, directives, preprocessor statements, labels, constants, and C64 memory-mapped registers
- **Hover documentation** - Detailed information for mnemonics, directives, preprocessor statements, functions, and hardware registers
- **Symbol navigation** - Jump to definition for labels, constants, variables, functions, macros, and pseudocommands
- **Document formatting** - Configurable code formatting with comment alignment, indentation management, and column-based layout
- **Semantic highlighting** - Syntax-aware token classification for better code visualization
- **C64 memory map integration** - Built-in knowledge of VIC-II, SID, CIA registers with I/O register descriptions from memory map
- **Cross-file symbols** - `#import` is followed, so a file is analysed together with everything it imports, as one translation unit
- **Multi-pass analysis** - Accurate program counter tracking and forward reference resolution

## Installation

### Quick Install (Recommended)

**macOS / Linux:**
```bash
curl -fsSL https://raw.githubusercontent.com/cybersorcerer/kickass_ls/main/install.sh | bash
```

**Windows (PowerShell):**
```powershell
iwr -useb https://raw.githubusercontent.com/cybersorcerer/kickass_ls/main/install.ps1 | iex
```

The installer will:
- Download the latest release for your platform
- Install the server binary to `~/.local/bin/` (Unix) or `%LOCALAPPDATA%\kickass_ls\bin\` (Windows)
- Install configuration files to `~/.config/kickass_ls/` (Unix) or `%LOCALAPPDATA%\kickass_ls\config\` (Windows)
- Update your PATH if needed

### Manual Installation

1. Download the appropriate archive for your platform from the [releases page](https://github.com/cybersorcerer/kickass_ls/releases):
   - macOS Apple Silicon: `kickass_ls-vX.X.X-darwin-arm64.tar.gz`
   - Linux x86_64: `kickass_ls-vX.X.X-linux-amd64.tar.gz`
   - Linux ARM64: `kickass_ls-vX.X.X-linux-arm64.tar.gz`
   - Windows x86_64: `kickass_ls-vX.X.X-windows-amd64.zip`

2. Extract the archive:
   ```bash
   # Unix/macOS
   tar -xzf kickass_ls-vX.X.X-*.tar.gz
   cd kickass_ls-vX.X.X-*/

   # Windows (PowerShell)
   Expand-Archive kickass_ls-vX.X.X-windows-amd64.zip
   cd kickass_ls-vX.X.X-windows-amd64
   ```

3. Run the included installation script:
   ```bash
   # Unix/macOS
   ./install.sh

   # Windows (PowerShell)
   .\install.ps1
   ```

### Building from Source

**Prerequisites:**
- Go 1.25.1 or later (the server alone builds with 1.21, the test client needs 1.25.1)
- Make (optional, for convenience)

**Build steps:**
```bash
# Clone the repository
git clone https://github.com/cybersorcerer/kickass_ls.git
cd kickass_ls

# Build for your current platform
make build

# Or build for all platforms
make build-all

# Install locally
make install
```

The server binary will be installed to `~/.local/bin/kickass_ls` and configuration files to `~/.config/kickass_ls/`.

## Editor Configuration

### Neovim

Using `nvim-lspconfig`:

```lua
local lspconfig = require('lspconfig')

-- Add kickass_ls to the LSP config
local configs = require('lspconfig.configs')
if not configs.kickass_ls then
  configs.kickass_ls = {
    default_config = {
      cmd = { 'kickass_ls' },
      filetypes = { 'kickasm', 'asm' },
      root_dir = lspconfig.util.root_pattern('.git', '.kickass'),
      settings = {},
    },
  }
end

-- Setup the LSP
lspconfig.kickass_ls.setup({
  on_attach = function(client, bufnr)
    -- Your keybindings and configuration here
    vim.keymap.set('n', 'gd', vim.lsp.buf.definition, { buffer = bufnr })
    vim.keymap.set('n', 'K', vim.lsp.buf.hover, { buffer = bufnr })
  end,
  capabilities = require('cmp_nvim_lsp').default_capabilities(),
})
```

**File type detection:**

Add to your `~/.config/nvim/filetype.lua`:
```lua
vim.filetype.add({
  extension = {
    asm = 'kickasm',
    s = 'kickasm',
  },
  pattern = {
    ['.*%.asm'] = 'kickasm',
  },
})
```

### Visual Studio Code

Create or edit `.vscode/settings.json` in your project:

```json
{
  "kickasm.lsp.enabled": true,
  "kickasm.lsp.serverPath": "/path/to/kickass_ls"
}
```

Note: A dedicated VSCode extension is planned but not yet available.

### Other LSP-Compatible Editors

The Kick Assembler Language Server implements the Language Server Protocol and should work with any LSP-compatible editor. Configure your editor to:

1. Launch `kickass_ls` as the language server
2. Associate `.asm` files with the Kick Assembler language
3. Set the workspace root to your project directory

## Language Features

### Diagnostics

Real-time error detection and validation:

- **Invalid mnemonics** - Unknown or misspelled 6502/6510 instructions
- **Addressing mode violations** - Instructions used with unsupported addressing modes
- **Branch distance errors** - Relative branches exceeding +127/-128 byte range
- **Invalid encodings** - Unrecognized encoding names in `.encoding` directive
- **Preprocessor block matching** - Detects unmatched `#if`/`#endif` blocks, orphaned `#else`/`#elif`
- **I/O register info** - Shows register descriptions from C64 memory map when accessing hardware registers
- **Syntax errors** - Malformed expressions, directives, or statements

### Code Completion

Context-aware completions for:

- **Mnemonics** - All standard and illegal 6502/6510 opcodes with addressing mode hints
- **Directives** - All 53 Kick Assembler directives (`.byte`, `.word`, `.const`, `.var`, `.macro`, `.segment`, etc.)
- **Preprocessor statements** - All 9 preprocessor directives (`#import`, `#importif`, `#importonce`, `#define`, `#undef`, `#if`, `#elif`, `#else`, `#endif`)
- **Labels** - Local and namespace-qualified labels
- **Constants and variables** - Defined with `.const` and `.var`
- **Functions and macros** - User-defined and built-in functions
- **C64 memory map** - VIC-II registers ($D000-$D02E), SID registers ($D400-$D418), CIA, Color RAM ($D800)
- **Built-in constants** - Predefined colors, screen codes, and system constants

Trigger characters: `.` (directives), `$` (memory addresses), `#` (preprocessor/immediate), ` ` (operands)

### Hover Information

Detailed documentation on hover:

- **Mnemonics** - Instruction description, addressing modes, cycle counts
- **Directives** - Syntax, description, and usage examples
- **Preprocessor statements** - Syntax and description for `#import`, `#define`, `#if`, etc.
- **Hardware registers** - Register function, bit fields, hardware-specific warnings (e.g., "CLEARED ON READ" for collision registers)
- **Built-in functions** - Parameter types, return values, and descriptions
- **Built-in constants** - Value and description for predefined constants
- **Labels and symbols** - Value, type, and scope information

### Go to Definition

Jump to definition for:

- Labels
- Constants (`.const`)
- Variables (`.var`)
- Functions (`.function`)
- Macros (`.macro`)
- Pseudocommands (`.pseudocommand`)
- Namespace members

### Document Symbols

Hierarchical symbol outline showing:

- Namespaces
- Functions and macros
- Constants and variables
- Labels
- Organized by scope and nesting

### Document Formatting

Configurable code formatting with:

- **Comment alignment** - Aligns end-of-line comments to a configurable column (default: column 40)
- **Indentation management** - Automatic indent/dedent for block structures (`.macro { }`, `.if { }`, etc.)
- **Origin line handling** - `*=` directives and `BasicUpstart2` always left-aligned at column 0
- **Configurable indent** - Choose between spaces or tabs, with configurable indent size
- **Range formatting** - Format entire document or selected range

### Semantic Highlighting

Syntax-aware token classification for:

- Mnemonics (standard, illegal, control flow)
- Directives and preprocessor statements
- Labels
- Constants and variables
- Functions and macros
- Registers and addressing modes
- Numbers (hex, binary, decimal)
- Strings and comments

## Project Structure

```
.
├── internal/lsp/           # LSP server implementation
│   ├── server.go                # LSP protocol handlers, completion, hover
│   ├── context_aware_lexer.go   # Tokenizer
│   ├── context_aware_parser.go  # Parser and AST
│   ├── context_aware_loader.go  # Loads the three JSON files
│   ├── analyze.go               # Semantic analysis
│   ├── semantic.go              # Semantic tokens
│   ├── formatter.go             # Document formatting
│   ├── workspace.go             # Import graph over the workspace folder
│   ├── translation_unit.go      # Splices imported files into one program
│   └── unit_analysis.go         # Analyses a file with its imports
├── kickass_cl/            # Test client
│   ├── main.go           # CLI interface
│   ├── client.go         # LSP client
│   ├── protocol.go       # Protocol types
│   └── runner.go         # Test runner
├── test-cases/           # Test suites
│   ├── regression-test/  # Regression tests
│   ├── 0.9.7-baseline/   # Baseline tests
│   └── test-files/       # Integration tests
├── kickass.json          # Kick Assembler directives
├── mnemonic.json         # 6502/6510 mnemonics
├── c64memory.json        # C64 memory map
├── Makefile              # Build automation
└── main.go               # Server entry point
```

## Development

### Prerequisites

- Go 1.25.1 or later
- Make (optional)
- Git

### Building

```bash
# Build server and test client
make build

# Build for specific platform
make darwin/arm64
make linux/amd64
make windows/amd64

# Build for all platforms
make build-all

# Create release packages
make release
```

### Testing

Go unit tests cover the lexer, parser, formatter, expression evaluation and the
tables loaded from the JSON files. Integration tests drive the running server
through the test client.

```bash
# Run the Go unit tests
make test

# Same, under the race detector
make test-race

# Run integration tests
make test-integration

# Run all regression tests
./run-regression-tests.sh

# Run specific test suite
build/kickass_cl -suite test-cases/regression-test/regression-suite.json -server build/kickass_ls
```

**Test client options:**
- `-suite <file>` - Run JSON test suite
- `-server <path>` - Path to server binary
- `-root <path>` - Root path for test files
- `-verbose` - Verbose output
- `-output <file>` - Write results as JSON
- `-html <file>` - Write results as an HTML report

## Server Configuration

The Kick Assembler Language Server is highly configurable. You can enable or disable various code analysis features and adjust their behavior to match your workflow.

### Configuration Profiles

The server supports runtime configuration through LSP settings. You can configure it in your editor or create project-specific settings.

### Available Settings

All settings are organized under the `kickass_ls` namespace:

#### General Analysis

- **warnUnusedLabels** (boolean, default: `true`)
  - Show warnings for labels that are defined but never used
  - Helps identify dead code and typos

#### 6502-Specific Features

##### Zero Page Optimization

- **zeroPageOptimization.enabled** (boolean, default: `true`)
- **zeroPageOptimization.showHints** (boolean, default: `true`)
  - Suggests using zero-page addressing when accessing $00-$FF addresses
  - Example: `LDA $0080` → Hint: "Consider zero-page addressing: LDA $80"
  - Saves 1 byte and 1 cycle per instruction

##### Branch Distance Validation

- **branchDistanceValidation.enabled** (boolean, default: `true`)
- **branchDistanceValidation.showWarnings** (boolean, default: `true`)
  - Validates that relative branches stay within -128 to +127 byte range
  - Shows exact distance and suggests using JMP for longer distances

##### Illegal Opcode Detection

- **illegalOpcodeDetection.enabled** (boolean, default: `true`)
- **illegalOpcodeDetection.showWarnings** (boolean, default: `true`)
  - Detects use of illegal/undocumented 6502 opcodes (SLO, RLA, etc.)
  - Warns about stability and compatibility issues

#### Hardware Bug Detection

- **hardwareBugDetection.enabled** (boolean, default: `true`)
- **hardwareBugDetection.showWarnings** (boolean, default: `true`)
- **hardwareBugDetection.jmpIndirectBug** (boolean, default: `true`)
  - Detects the famous JMP ($xxFF) page boundary bug
  - Example: `JMP ($10FF)` → Warning: "JMP indirect wraps to $1000 instead of $1100"
  - Critical for avoiding hard-to-debug issues

#### Memory Layout Analysis

- **memoryLayoutAnalysis.enabled** (boolean, default: `true`)
- **memoryLayoutAnalysis.showIOAccess** (boolean, default: `true`)
- **memoryLayoutAnalysis.showStackWarnings** (boolean, default: `true`)
- **memoryLayoutAnalysis.showROMWriteWarnings** (boolean, default: `true`)
  - Analyzes memory access patterns
  - Warns about writes to the KERNAL ROM ($E000-$FFFF)
  - Detects stack issues ($0100-$01FF)
  - Highlights I/O register access ($D000-$DFFF)
  - The ranges come from the `areas` section of `c64memory.json`

#### Code Quality Features

##### Magic Number Detection

- **magicNumberDetection.enabled** (boolean, default: `true`)
- **magicNumberDetection.showHints** (boolean, default: `true`)
- **magicNumberDetection.c64Addresses** (boolean, default: `true`)
  - Detects hardcoded numbers that should be named constants
  - Names every address listed in `c64memory.json`
  - Example: `STA $D020` → Hint: "Consider defining constant for Border Color Register ($D020)"

##### Dead Code Detection

- **deadCodeDetection.enabled** (boolean, default: `true`)
- **deadCodeDetection.showWarnings** (boolean, default: `true`)
  - Finds unreachable code after unconditional jumps
  - Detects code after RTS with no label

##### Style Guide Enforcement

- **styleGuideEnforcement.enabled** (boolean, default: `true`)
- **styleGuideEnforcement.showHints** (boolean, default: `true`)
- **styleGuideEnforcement.upperCaseConstants** (boolean, default: `true`)
- **styleGuideEnforcement.descriptiveLabels** (boolean, default: `true`)
  - Suggests UPPER_CASE naming for constants
  - Warns about very short label names (< 3 characters)

#### Formatting Options

- **formatting.enabled** (boolean, default: `true`)
  - Master switch for document formatting
- **formatting.indentSize** (integer, default: `8`)
  - Number of spaces per indent level
- **formatting.useSpaces** (boolean, default: `true`)
  - Use spaces (`true`) or tabs (`false`) for indentation
- **formatting.alignComments** (boolean, default: `true`)
  - Align end-of-line comments to a common column
- **formatting.commentColumn** (integer, default: `40`)
  - Column for comment alignment (0 = auto-calculate based on longest code line)

### Configuration Examples

#### Neovim (nvim-lspconfig)

```lua
local lspconfig = require('lspconfig')

lspconfig.kickass_ls.setup({
  settings = {
    kickass_ls = {
      -- Enable all features (default profile)
      warnUnusedLabels = true,
      zeroPageOptimization = {
        enabled = true,
        showHints = true,
      },
      branchDistanceValidation = {
        enabled = true,
        showWarnings = true,
      },
      illegalOpcodeDetection = {
        enabled = true,
        showWarnings = true,
      },
      hardwareBugDetection = {
        enabled = true,
        showWarnings = true,
        jmpIndirectBug = true,
      },
      memoryLayoutAnalysis = {
        enabled = true,
        showIOAccess = true,
        showStackWarnings = true,
        showROMWriteWarnings = true,
      },
      magicNumberDetection = {
        enabled = true,
        showHints = true,
        c64Addresses = true,
      },
      deadCodeDetection = {
        enabled = true,
        showWarnings = true,
      },
      styleGuideEnforcement = {
        enabled = true,
        showHints = true,
        upperCaseConstants = true,
        descriptiveLabels = true,
      },
    },
  },
})
```

#### Minimal Profile (Only Critical Errors)

```lua
settings = {
  kickass_ls = {
    warnUnusedLabels = false,
    zeroPageOptimization = { enabled = false },
    branchDistanceValidation = { enabled = true, showWarnings = true },
    illegalOpcodeDetection = { enabled = false },
    hardwareBugDetection = { enabled = true, showWarnings = true },
    memoryLayoutAnalysis = { enabled = false },
    magicNumberDetection = { enabled = false },
    deadCodeDetection = { enabled = false },
    styleGuideEnforcement = { enabled = false },
  },
}
```

#### Legacy Code Profile (Less Strict)

```lua
settings = {
  kickass_ls = {
    warnUnusedLabels = false,
    zeroPageOptimization = { enabled = true, showHints = false },
    branchDistanceValidation = { enabled = true, showWarnings = true },
    illegalOpcodeDetection = { enabled = false },
    hardwareBugDetection = { enabled = true, showWarnings = true },
    memoryLayoutAnalysis = { enabled = false },
    magicNumberDetection = { enabled = false },
    deadCodeDetection = { enabled = false },
    styleGuideEnforcement = { enabled = false },
  },
}
```

### Project-Specific Configuration

Create a `.kickass_ls.json` file in your project root:

```json
{
  "kickass_ls": {
    "warnUnusedLabels": true,
    "zeroPageOptimization": {
      "enabled": true,
      "showHints": true
    },
    "styleGuideEnforcement": {
      "enabled": false
    }
  }
}
```

The server will automatically use project-specific settings when found.

### Command-Line Flags

When starting the server directly (outside LSP mode):

- `--version` / `-v` - Show version information and exit
- `--debug` - Enable debug logging to `~/.local/share/kickass_ls/log/kickass_ls.log`
- `--warn-unused-labels=false` - Turn off warnings about unused labels, constants and variables (on by default, the LSP setting `warnUnusedLabels` takes precedence)
- `--config-dir <path>` - Directory holding `kickass.json`, `mnemonic.json` and `c64memory.json`. Defaults to `~/.config/kickass_ls`. A packaged install can point this at the data files shipped next to the binary

Example:

```bash
kickass_ls --version
kickass_ls --debug
kickass_ls --config-dir /opt/kickass_ls/share
```

## Configuration Files

The language server uses three JSON configuration files. It reads them from `~/.config/kickass_ls/`, or from the directory named by `--config-dir`:

### kickass.json

Defines Kick Assembler directives with syntax, parameters, and descriptions. Used for:
- Directive validation
- Code completion
- Hover documentation

### mnemonic.json

Defines all 6502/6510 mnemonics including:
- Standard opcodes
- Illegal/undocumented opcodes
- Addressing modes
- Cycle counts
- Flags affected

### c64memory.json

C64 memory map with hardware registers:
- VIC-II registers ($D000-$D02E)
- SID registers ($D400-$D418)
- CIA registers ($DC00-$DCFF, $DD00-$DDFF)
- Color RAM ($D800-$DBE7)
- Kernal ROM addresses
- Hardware-specific tips and warnings
- The `areas` used by the memory layout checks: `io`, `stack` and `kernalRom`, each with a `start` and `end` address

These files are the single source of truth for the language server. Custom configurations can be added by editing these files.

## Contributing

Contributions are welcome! Please:

1. Fork the repository
2. Create a feature branch (`git checkout -b feature/amazing-feature`)
3. Commit your changes (`git commit -m 'Add amazing feature'`)
4. Push to the branch (`git push origin feature/amazing-feature`)
5. Open a Pull Request

**Development guidelines:**
- Follow Go best practices and conventions
- Add tests for new features
- Update documentation as needed
- Ensure all tests pass before submitting PR

## License

Copyright 2025-2026 Ronny Funk

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

```text
http://www.apache.org/licenses/LICENSE-2.0
```

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.

---

## Support

This project is developed with love for the retro computing community. If you find it useful and want to support its continued development, consider sponsoring:

- [GitHub Sponsors](https://github.com/sponsors/cybersorcerer) - Preferred method
- [Ko-fi](https://ko-fi.com/yourusername) - For one-time donations

Your support helps maintain and improve this tool. Thank you!

---

**Note:** This is a Language Server implementation. It provides the backend language intelligence. You will need to configure your editor/IDE to use this server for Kick Assembler files.

For issues, feature requests, or questions, please visit the [GitHub repository](https://github.com/cybersorcerer/kickass_ls).
