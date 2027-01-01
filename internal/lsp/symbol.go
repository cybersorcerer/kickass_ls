package lsp

import (
	"fmt"
	"regexp"
	"strings"

	"c64.nvim/internal/log"
)

// SymbolKind defines the type of a symbol (constant, variable, etc.).
type SymbolKind int

const (
	UnknownSymbol SymbolKind = iota
	Constant
	Variable // Note: In Kick Assembler, .var can be reassigned.
	Label
	MultiLabel // Multi labels that can be declared multiple times (!label:)
	Function
	Macro
	PseudoCommand
	Namespace
	Parameter
)

// String returns a human-readable representation of the SymbolKind.
func (sk SymbolKind) String() string {
	switch sk {
	case Constant:
		return "constant"
	case Variable:
		return "variable"
	case Label:
		return "label"
	case MultiLabel:
		return "multilabel"
	case Function:
		return "function"
	case Macro:
		return "macro"
	case PseudoCommand:
		return "pseudocommand"
	case Namespace:
		return "namespace"
	case Parameter:
		return "parameter"
	default:
		return "unknown"
	}
}

// Position represents a location in the code (line and character).
type Position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

// Symbol represents a single symbol in the code.
type Symbol struct {
	Name       string
	Kind       SymbolKind
	Value      string          // e.g., the value of a constant
	Position   Position        // The position of the definition
	URI        string          // Document the definition lives in, for cross file jumps
	Scope      *Scope          // The scope in which the symbol is defined
	Params     []string        // For functions and macros
	Optional   map[string]bool // Parameters of a pseudocommand that may be missing
	Signature  string          // For functions and macros
	UsageCount int             // To track references
	Branch     string          // the branches of #if around the definition
	// Enhanced semantic analysis fields
	Address   int64      // Memory address of symbol (for labels, constants)
	Order     int        // Position among the multi labels of the source
	Size      int64      // Size in bytes (for data symbols)
	CrossRefs []Position // All usage positions for cross-references
}

// Scope represents a scope (e.g., a file, a namespace, or a function).
type Scope struct {
	Name     string
	IsBody   bool // body of a function, macro or pseudocommand, not reachable by name
	Parent   *Scope
	Children []*Scope
	Symbols  map[string]*Symbol
	Range    Range // The range this scope covers in the document
	Uri      string
}

// Range represents a range in the code (start and end).
type Range struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

// NewRootScope creates a new root scope for a document.
func NewRootScope(uri string) *Scope {
	return &Scope{
		Name:     "root",
		Symbols:  make(map[string]*Symbol),
		Children: make([]*Scope, 0),
		Uri:      uri,
	}
}

// symbolKey returns the key a symbol is stored under. Functions, macros and
// pseudocommands live apart from each other and from all other names, and
// functions may share a name if the number of their parameters differs.
func symbolKey(symbol *Symbol) string {
	switch symbol.Kind {
	case Function:
		return fmt.Sprintf("%s(%d)", symbol.Name, len(symbol.Params))
	case Macro:
		return symbol.Name + "()"
	case PseudoCommand:
		return symbol.Name + ":"
	}
	return symbol.Name
}

// AddSymbol adds a symbol to the scope.
func (s *Scope) AddSymbol(symbol *Symbol) error {
	key := symbolKey(symbol)
	if existing, exists := s.Symbols[key]; exists {
		if existing.Branch != symbol.Branch {
			// Only one of them may be assembled; the conditions are not
			// evaluated. The first one stands for both.
			return nil
		}
		return fmt.Errorf("symbol '%s' already defined in this scope (originally defined at line %d)", symbol.Name, existing.Position.Line+1)
	}
	log.Debug("Adding symbol '%s' to scope '%s'", symbol.Name, s.Name)
	s.Symbols[key] = symbol
	return nil
}

// AddChildScope adds a child scope.
func (s *Scope) AddChildScope(child *Scope) {
	child.Parent = s
	s.Children = append(s.Children, child)
}

// FindSymbol searches for a symbol, starting in the current scope and then recursively in parent scopes.
// It also handles qualified names (e.g., namespace.symbol). Functions, macros
// and pseudocommands are only found if nothing else has the name.
func (s *Scope) FindSymbol(name string) (*Symbol, bool) {
	name = normalizeLabel(name)
	if symbol := s.search(name, func(scope *Scope, name string) *Symbol { return scope.Symbols[name] }); symbol != nil {
		return symbol, true
	}
	for _, kind := range []SymbolKind{Function, Macro, PseudoCommand} {
		if symbol, found := s.FindCallable(name, kind, -1); found {
			return symbol, true
		}
	}
	return nil, false
}

// FindCallable searches like FindSymbol, but only for functions, macros or
// pseudocommands. Of functions with the same name the one with the given number
// of parameters is preferred.
func (s *Scope) FindCallable(name string, kind SymbolKind, args int) (*Symbol, bool) {
	symbol := s.search(name, func(scope *Scope, name string) *Symbol {
		return scope.Symbols[symbolKey(&Symbol{Name: name, Kind: kind, Params: make([]string, max(args, 0))})]
	})
	if symbol == nil && kind == Function {
		symbol = s.search(name, func(scope *Scope, name string) *Symbol {
			var first *Symbol
			for _, candidate := range scope.Symbols {
				if candidate.Kind == Function && candidate.Name == name &&
					(first == nil || len(candidate.Params) < len(first.Params)) {
					first = candidate
				}
			}
			return first
		})
	}
	return symbol, symbol != nil
}

// search walks from the current scope outwards until pick returns a symbol. For
// a qualified name pick gets the scope named by its front parts.
func (s *Scope) search(name string, pick func(scope *Scope, name string) *Symbol) *Symbol {
	parts := strings.Split(name, ".")

	for scope := s; scope != nil; scope = scope.Parent {
		inner, rest := scope, parts
		for len(rest) > 1 {
			next := inner.FindNamespace(rest[0])
			if next == nil {
				break
			}
			inner, rest = next, rest[1:]
		}
		if len(parts) > 1 && inner == scope {
			continue // not the name of a scope in here
		}
		if symbol := pick(inner, rest[0]); symbol != nil {
			return symbol
		}
	}

	return nil
}

// statementStart matches what may stand in front of a statement on its line:
// braces and labels.
var statementStart = regexp.MustCompile(`^(?:.*[{}])?\s*(?:[!@]?\w*:\s*)*$`)

// findUsed finds the symbol meant by name at column char of line. The text
// around it tells a function, macro or pseudocommand from other symbols with the
// same name. s is the scope around the position.
func (s *Scope) findUsed(line string, char int, name string) (*Symbol, bool) {
	start, end := min(char, len(line)), min(char, len(line))
	for start > 0 && isWordChar(line[start-1]) {
		start--
	}
	for end < len(line) && isWordChar(line[end]) {
		end++
	}
	before, behind := strings.TrimSuffix(line[:start], "@"), strings.TrimLeft(line[end:], " \t")
	if before != line[:start] {
		for s.Parent != nil {
			s = s.Parent // '@' names the root scope
		}
	}

	name = normalizeLabel(name)
	kind, args := UnknownSymbol, -1
	words := strings.Fields(strings.ToLower(before))
	switch {
	case len(words) > 0 && words[len(words)-1] == ".pseudocommand":
		kind = PseudoCommand
	case len(words) > 0 && words[len(words)-1] == ".macro":
		kind = Macro
	case strings.HasPrefix(behind, "(") && !statementStart.MatchString(before):
		kind, args = Function, countArguments(behind)
	case strings.HasPrefix(line[end:], "("):
		kind = Macro
	case !strings.HasPrefix(line[end:], ":") && statementStart.MatchString(before):
		kind = PseudoCommand
	}
	if kind != UnknownSymbol {
		if symbol, found := s.FindCallable(name, kind, args); found {
			return symbol, true
		}
	}
	return s.FindSymbol(name)
}

// countArguments counts the arguments in the parentheses text starts with.
func countArguments(text string) int {
	text, _ = blankComments(text, true)
	depth, commas := 0, 0
	for i, c := range text {
		switch c {
		case '(', '[':
			depth++
		case ')', ']':
			depth--
			if depth == 0 {
				if strings.TrimSpace(text[1:i]) == "" {
					return 0
				}
				return commas + 1
			}
		case ',':
			if depth == 1 {
				commas++
			}
		}
	}
	return commas + 1
}

// FindNamespace searches for a namespace scope with the given name.
func (s *Scope) FindNamespace(name string) *Scope {
	for _, child := range s.Children {
		if child.Name == name && !child.IsBody {
			return child
		}
	}
	return nil
}

// FindAllVisibleSymbols collects all symbols that are visible from a specific point in the code.
func (s *Scope) FindAllVisibleSymbols(lineNumber int) []*Symbol {
	var visibleSymbols []*Symbol

	// Find the innermost scope that encloses the current line number
	currentScope := s.findInnermostScope(lineNumber)

	// Collect symbols from the current scope up to the root. A name in an inner
	// scope hides the same name further out.
	seen := map[string]bool{}
	for scope := currentScope; scope != nil; scope = scope.Parent {
		for name, symbol := range scope.Symbols {
			if !seen[name] {
				seen[name] = true
				visibleSymbols = append(visibleSymbols, symbol)
			}
		}
	}

	return visibleSymbols
}

// findInnermostScope finds the most specific scope for a given line number.
func (s *Scope) findInnermostScope(lineNumber int) *Scope {
	for _, child := range s.Children {
		// Defensive check: Ensure the child scope has a valid range before checking containment.
		// A zero-value End.Line indicates an incompletely parsed scope.
		if child.Range.End.Line == 0 && child.Range.Start.Line == 0 {
			continue
		}
		if lineNumber >= child.Range.Start.Line && lineNumber <= child.Range.End.Line {
			return child.findInnermostScope(lineNumber) // Recurse into the matching child scope
		}
	}
	return s // No more specific child scope found, so this is the innermost one
}

// scopeAt finds the innermost scope around a position of a document. The scopes
// of a translation unit come from several documents, so the lines alone do not
// tell them apart.
func (s *Scope) scopeAt(uri string, pos Position) *Scope {
	for _, child := range s.Children {
		start, end := child.Range.Start, child.Range.End
		if child.Uri != uri || pos.Line < start.Line || pos.Line > end.Line {
			continue
		}
		if pos.Line == start.Line && pos.Character < start.Character {
			continue
		}
		// The end of a macro or function is only known by its line
		if pos.Line == end.Line && end.Character > 0 && pos.Character > end.Character {
			continue
		}
		return child.scopeAt(uri, pos)
	}
	return s
}

// contains tells whether other is this scope or lies inside it.
func (s *Scope) contains(other *Scope) bool {
	for ; other != nil; other = other.Parent {
		if other == s {
			return true
		}
	}
	return false
}

// Reference represents a reference to a symbol in the code
type Reference struct {
	Position Position `json:"position"`
	Uri      string   `json:"uri"`
}

// FindAllReferences finds all references to a symbol in the document. s is the
// root of the symbol tree.
func (s *Scope) FindAllReferences(symbol *Symbol, documentText, uri string) []Location {
	references := []Location{}

	// Split document into lines for searching. A name in a comment or in a
	// string is no reference.
	code, _ := blankComments(documentText, true)
	lines := strings.Split(code, "\n")

	// Search through all lines
	for lineNum, line := range lines {
		// Find all occurrences of the symbol in this line
		for _, reference := range findReferencesInLine(line, lineNum, symbol.Name, uri) {
			// The same name may mean another symbol here. Look it up with the
			// scope names in front of it, as in "block.label".
			start := reference.Range.Start
			first := start.Character
			for first > 0 && isWordChar(line[first-1]) {
				first--
			}
			name := line[first:start.Character] + symbol.Name
			if found, ok := s.scopeAt(uri, start).findUsed(line, start.Character, name); ok && found == symbol {
				references = append(references, reference)
			}
		}
	}

	return references
}

// findReferencesInLine finds all references to a symbol in a single line
func findReferencesInLine(line string, lineNum int, symbolName, uri string) []Location {
	references := []Location{}

	// Convert line to lowercase for case-insensitive search, but preserve original positions
	lowerLine := strings.ToLower(line)
	lowerSymbol := strings.ToLower(symbolName)

	// Find all occurrences
	searchIndex := 0
	for {
		index := strings.Index(lowerLine[searchIndex:], lowerSymbol)
		if index == -1 {
			break
		}

		actualIndex := searchIndex + index

		// Check if this is a complete word (not part of another identifier)
		if isCompleteWord(line, actualIndex, len(symbolName)) {
			references = append(references, Location{
				URI: uri,
				Range: Range{
					Start: Position{Line: lineNum, Character: actualIndex},
					End:   Position{Line: lineNum, Character: actualIndex + len(symbolName)},
				},
			})
		}

		searchIndex = actualIndex + 1
	}

	return references
}

// isCompleteWord checks if the found text is a complete word and not part of another identifier.
// The parts of a qualified name like "block.label" are words of their own.
func isCompleteWord(line string, startPos, length int) bool {
	endPos := startPos + length

	// Check character before (if exists)
	if startPos > 0 {
		charBefore := line[startPos-1]
		if charBefore != '.' && isWordChar(charBefore) {
			return false
		}
	}

	// Check character after (if exists)
	if endPos < len(line) {
		charAfter := line[endPos]
		if charAfter != '.' && isWordChar(charAfter) {
			return false
		}
	}

	return true
}

// isWordChar checks if a character is part of a word (identifier)
func isWordChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '.'
}

// normalizeLabel removes trailing colon from labels
func normalizeLabel(label string) string {
	return strings.TrimSuffix(label, ":")
}

// blankComments replaces every comment of text with blanks, and with literals
// set the strings as well. Line breaks stay, so all positions remain valid. The
// second result tells whether text ends inside a comment.
func blankComments(text string, literals bool) (string, bool) {
	out := []byte(text)
	var quote byte                // open string, 0 outside
	line, block := false, false   // inside a // or ; comment, inside a block comment
	depth := 0                    // a ; in parentheses separates the parts of .for
	blank := func(from, to int) { // bytes, a line break is never blanked
		for i := from; i < to; i++ {
			out[i] = ' '
		}
	}

	for i := 0; i < len(text); i++ {
		c := text[i]
		next := byte(0)
		if i+1 < len(text) {
			next = text[i+1]
		}
		switch {
		case c == '\n':
			quote, line, depth = 0, false, 0
		case block:
			blank(i, i+1)
			if c == '*' && next == '/' {
				blank(i+1, i+2)
				block = false
				i++
			}
		case line:
			blank(i, i+1)
		case quote != 0:
			if literals {
				blank(i, i+1)
			}
			if c == '\\' && next != 0 && next != '\n' {
				if literals {
					blank(i+1, i+2)
				}
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
			if literals {
				blank(i, i+1)
			}
		case c == '/' && next == '*':
			blank(i, i+2)
			block = true
			i++
		case c == '/' && next == '/', c == ';' && depth == 0:
			blank(i, i+1)
			line = true
		case c == '(':
			depth++
		case c == ')' && depth > 0:
			depth--
		}
	}
	return string(out), line || block
}
