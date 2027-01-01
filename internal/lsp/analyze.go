package lsp

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	log "c64.nvim/internal/log"
)

// ForwardReference represents an unresolved symbol reference
type ForwardReference struct {
	SymbolName   string
	Position     Position
	Context      string // Where this reference occurs (e.g., "branch", "operand")
	PC           int64  // Program counter where this reference occurs (for branch distance calculation)
	IsMultiLabel bool   // True if this is a multi-label reference
	Direction    rune   // '+' for forward, '-' for backward (only for multi-labels)
	Skip         int    // How many labels to skip: 1 for "!loop+", 3 for "!+++"
	Defined      int    // Multi labels defined in front of the reference (only for multi-labels)
	URI          string // Document the reference occurs in
	Namespace    string // Namespace or block the reference occurs in
}

// MacroDefinition represents a macro with enhanced analysis
type MacroDefinition struct {
	Name        string
	Parameters  []string
	LocalLabels []string
	Body        []Statement
	UsageCount  int
}

// MemoryMap represents the C64 memory layout for assembler context. The ranges
// come from the areas section of c64memory.json.
type MemoryMap struct {
	Stack     Range64
	IO        Range64
	KernalROM Range64
}

// Range64 represents a memory address range
type Range64 struct {
	Start int64
	End   int64
}

// noRange contains no address. It stands in for an area c64memory.json does
// not define, so the check that relies on it never fires.
var noRange = Range64{Start: 0, End: -1}

// Contains reports whether addr lies in the range.
func (r Range64) Contains(addr int64) bool {
	return addr >= r.Start && addr <= r.End
}

// CPUFlags represents 6502 processor flags state
type CPUFlags struct {
	N, Z, C, V, I, D bool  // 6502 flags: Negative, Zero, Carry, Overflow, Interrupt, Decimal
	LastModified     Token // Where were they last set?
}

// Segment is a Kick Assembler memory segment. The program counter belongs to
// the segment, not the document: switching back to a segment resumes where it
// was left.
type Segment struct {
	Start   int64
	PC      int64
	Virtual bool
}

// AnalysisContext holds enhanced analysis state
type AnalysisContext struct {
	CurrentPC          int64                       // Track program counter
	CurrentSegment     string                      // Segment CurrentPC belongs to
	Segments           map[string]*Segment         // Segments declared by .segmentdef
	DefinedLabels      map[string]*Symbol          // Labels with addresses
	DefinedMultiLabels map[string][]*Symbol        // Multi labels: Name → [Instance1, Instance2, ...]
	MultiLabelCount    int                         // Multi labels defined so far
	DefinedSymbols     map[string]bool             // Symbols defined via .define directive
	ForwardRefs        []ForwardReference          // Unresolved references
	MacroDefinitions   map[string]*MacroDefinition // Macro definitions
	MemoryMap          *MemoryMap                  // C64/6502 memory layout
	CPUFlags           *CPUFlags                   // Processor flags state
	CurrentNamespace   string                      // Current namespace context for label resolution
	NamespaceStack     []string                    // Stack for nested namespaces
	OpenIfs            []string                    // File of every open #if, innermost last
	branchPCs          []branchPC                  // the open #if blocks
}

// branchPC holds the addresses of an #if block while its branches are measured.
type branchPC struct {
	start, shortest int64
	complete        bool // there is an #else
}

// measureBranches lets every branch of an #if block start at the same address.
// Which one is assembled is not known. Behind the block the shortest one counts,
// so that no branch distance is reported that may be fine.
func (ctx *AnalysisContext) measureBranches(directive string) {
	if directive == "#if" {
		ctx.branchPCs = append(ctx.branchPCs, branchPC{start: ctx.CurrentPC, shortest: math.MaxInt64})
		return
	}
	last := len(ctx.branchPCs) - 1
	if last < 0 {
		return
	}
	block := &ctx.branchPCs[last]
	switch directive {
	case "#elif", "#else":
		block.shortest = min(block.shortest, ctx.CurrentPC)
		block.complete = block.complete || directive == "#else"
		ctx.CurrentPC = block.start
	case "#endif":
		ctx.CurrentPC = min(block.shortest, ctx.CurrentPC)
		if !block.complete {
			ctx.CurrentPC = min(ctx.CurrentPC, block.start)
		}
		ctx.branchPCs = ctx.branchPCs[:last]
	}
}

// NewAnalysisContext creates a new enhanced analysis context
func NewAnalysisContext() *AnalysisContext {
	defaultSegment := &Segment{Start: 0x1000, PC: 0x1000}
	return &AnalysisContext{
		CurrentPC:          0x1000, // Default start address
		CurrentSegment:     "Default",
		Segments:           map[string]*Segment{"Default": defaultSegment},
		DefinedLabels:      make(map[string]*Symbol),
		DefinedMultiLabels: make(map[string][]*Symbol),
		DefinedSymbols:     make(map[string]bool),
		ForwardRefs:        []ForwardReference{},
		MacroDefinitions:   make(map[string]*MacroDefinition),
		MemoryMap:          NewC64MemoryMap(),
		CPUFlags:           &CPUFlags{},
		CurrentNamespace:   "",
		NamespaceStack:     []string{},
	}
}

// closeIf closes the innermost open #if of the given file, or the innermost one
// of all if that file has none open.
func (ctx *AnalysisContext) closeIf(file string) {
	index := len(ctx.OpenIfs) - 1
	for i := index; i >= 0; i-- {
		if ctx.OpenIfs[i] == file {
			index = i
			break
		}
	}
	ctx.OpenIfs = append(ctx.OpenIfs[:index], ctx.OpenIfs[index+1:]...)
}

// getQualifiedLabelName returns the fully qualified label name with namespace prefix
func (ctx *AnalysisContext) getQualifiedLabelName(label string) string {
	if ctx.CurrentNamespace == "" {
		return label
	}
	return ctx.CurrentNamespace + "." + label
}

// definedName returns the name a definition is stored under. A name marked with
// '@' belongs to the root scope.
func (ctx *AnalysisContext) definedName(name string, root bool) string {
	if root {
		return name
	}
	return ctx.getQualifiedLabelName(name)
}

// visibleNames returns the names a label may be stored under when it is used in
// the current namespace or block: from the innermost scope to the outermost.
func (ctx *AnalysisContext) visibleNames(label string) []string {
	var names []string
	for outer := ctx.CurrentNamespace; outer != ""; {
		names = append(names, outer+"."+label)
		outer = outer[:max(strings.LastIndex(outer, "."), 0)]
	}
	return append(names, label)
}

// enterScope makes name the current namespace and returns the function that
// leaves it again.
func (ctx *AnalysisContext) enterScope(name string) func() {
	outer := ctx.CurrentNamespace
	ctx.CurrentNamespace = ctx.getQualifiedLabelName(name)
	return func() { ctx.CurrentNamespace = outer }
}

// enterBlock enters the scope of a block, if it has one of its own.
func (ctx *AnalysisContext) enterBlock(block *BlockStatement) func() {
	if block.Scope == nil {
		return func() {}
	}
	name := block.Scope.Name
	if name == "{}" {
		name = fmt.Sprintf("{%p}", block.Scope) // unnamed, must not be mixed up with another one
	}
	return ctx.enterScope(name)
}

// lookupLabel searches for a label in the current scope first, then outwards
func (ctx *AnalysisContext) lookupLabel(label string) (*Symbol, bool) {
	for _, name := range ctx.visibleNames(label) {
		if symbol, found := ctx.DefinedLabels[name]; found {
			return symbol, true
		}
	}
	return nil, false
}

// multiLabelSkipCount returns how many labels a reference skips. Repeating the
// sign skips instances: "!loop+" is the next one, "!+++" the third (manual 2.4).
// A literal without a trailing sign counts as one.
func multiLabelSkipCount(literal string) int {
	count := 0
	for i := len(literal) - 1; i >= 0; i-- {
		if literal[i] != '+' && literal[i] != '-' {
			break
		}
		count++
	}
	if count < 1 {
		return 1
	}
	return count
}

// lookupMultiLabel searches for a multi-label instance based on direction and position
// direction: '+' for forward (next instance), '-' for backward (previous instance)
// defined: how many multi labels the source defines in front of the reference. Kick
// Assembler goes by the order in the source, not by the address
// skip: how many matching instances to step over, 1 being the nearest one
// Returns the appropriate instance or nil if not found
func (ctx *AnalysisContext) lookupMultiLabel(label string, direction rune, defined int, skip int) (*Symbol, bool) {
	// All instances of the enclosing scopes are visible
	var instances []*Symbol
	for _, name := range ctx.visibleNames(label) {
		instances = append(instances, ctx.DefinedMultiLabels[name]...)
	}
	sort.SliceStable(instances, func(i, j int) bool {
		return instances[i].Order < instances[j].Order
	})

	if len(instances) == 0 {
		return nil, false
	}

	if skip < 1 {
		skip = 1
	}

	switch direction {
	case '+':
		// Forward: step over instances behind the reference
		remaining := skip
		for _, inst := range instances {
			if inst.Order >= defined {
				remaining--
				if remaining == 0 {
					return inst, true
				}
			}
		}
	case '-':
		// Backward: step over instances in front of the reference
		remaining := skip
		for i := len(instances) - 1; i >= 0; i-- {
			if instances[i].Order < defined {
				remaining--
				if remaining == 0 {
					return instances[i], true
				}
			}
		}
	}

	return nil, false
}

// getAllMultiLabelInstances returns the instances of a multi-label in every scope (for "Find All Definitions")
func (ctx *AnalysisContext) getAllMultiLabelInstances(label string) ([]*Symbol, bool) {
	var all []*Symbol
	for name, instances := range ctx.DefinedMultiLabels {
		if name == label || strings.HasSuffix(name, "."+label) {
			all = append(all, instances...)
		}
	}
	return all, len(all) > 0
}

// NewC64MemoryMap creates the C64 memory map from the areas of c64memory.json.
func NewC64MemoryMap() *MemoryMap {
	area := func(name string) Range64 {
		if ctx := GetProcessorContext(); ctx != nil {
			if r, ok := ctx.MemoryAreas[name]; ok {
				return r
			}
		}
		return noRange
	}
	return &MemoryMap{
		Stack:     area("stack"),
		IO:        area("io"),
		KernalROM: area("kernalRom"),
	}
}

// IsROMArea checks if an address is in ROM for assembler context
// Only warns about areas that are typically ROM and cannot be easily switched
func (mm *MemoryMap) IsROMArea(addr int64) bool {
	// For assembler context, be conservative:
	// - CartridgeLow: Usually not present during development
	// - BasicROM: Often switched out for assembler programs
	// - KernalROM: Always ROM, cannot be switched easily
	return mm.KernalROM.Contains(addr)
}

// IsIOArea checks if an address is in I/O space
func (mm *MemoryMap) IsIOArea(addr int64) bool {
	return mm.IO.Contains(addr)
}

// IsStackArea checks if an address is in the processor stack
func (mm *MemoryMap) IsStackArea(addr int64) bool {
	return mm.Stack.Contains(addr)
}

// exactMemoryRegion returns the c64memory.json entry starting at addr, or nil.
// Addresses inside a larger region do not count: they are not what the entry
// names.
func exactMemoryRegion(addr int64) *MemoryRegion {
	ctx := GetProcessorContext()
	if ctx == nil || addr < 0 || addr > 0xFFFF {
		return nil
	}
	if region := ctx.GetMemoryRegion(uint16(addr)); region != nil && int64(region.Address) == addr {
		return region
	}
	return nil
}

// SemanticAnalyzer performs semantic analysis on the AST, after the initial scope has been built.
// This includes tasks like resolving symbols, checking for unused symbols, etc.
type SemanticAnalyzer struct {
	scope       *Scope
	diagnostics []Diagnostic
	// documentLines holds the source of every document in the translation unit,
	// keyed by URI. A unit is spliced from several files, so a line number only
	// means something together with the file the token came from.
	documentLines map[string][]string
	// Enhanced analysis context
	context *AnalysisContext
	// Track if we're inside a macro or function template (for skipping PC-based validations)
	inMacroOrFunction bool
}

// NewSemanticAnalyzer creates an analyzer for a single document.
func NewSemanticAnalyzer(scope *Scope, text string) *SemanticAnalyzer {
	return NewSemanticAnalyzerForUnit(scope, map[string]string{"": text})
}

// NewSemanticAnalyzerForUnit creates an analyzer over a translation unit,
// given the source of every document that contributed to it.
func NewSemanticAnalyzerForUnit(scope *Scope, sources map[string]string) *SemanticAnalyzer {
	lines := make(map[string][]string, len(sources))
	for uri, text := range sources {
		lines[uri] = strings.Split(text, "\n")
	}
	analyzer := newSemanticAnalyzer(scope)
	analyzer.documentLines = lines
	return analyzer
}

func newSemanticAnalyzer(scope *Scope) *SemanticAnalyzer {
	return &SemanticAnalyzer{
		scope:         scope,
		diagnostics:   nil,
		documentLines: map[string][]string{},
		context:       NewAnalysisContext(),
	}
}

// GetContext returns the analysis context (for use by Goto Definition, etc.)
func (a *SemanticAnalyzer) GetContext() *AnalysisContext {
	return a.context
}

// Analyze starts the enhanced multi-pass analysis of the program.
func (a *SemanticAnalyzer) Analyze(program *Program) []Diagnostic {
	if program == nil {
		return a.diagnostics
	}

	// Pass 1: Address calculation and label collection
	a.pass1AddressCalculation(program.Statements)

	// Pass 2: Forward reference resolution
	a.pass2ForwardReferenceResolution()

	// Pass 3: Traditional usage analysis (existing)
	// Reset PC to start address for Pass 3 (PC was modified during Pass 1)
	a.context.CurrentPC = 0x1000
	a.walkStatements(program.Statements, a.scope)

	// Pass 4: Dead code detection
	a.pass4DeadCodeDetection(program.Statements)

	// Check for unclosed #if blocks
	if a.context != nil {
		unclosed := make(map[string]int)
		for _, file := range a.context.OpenIfs {
			unclosed[file]++
		}
		for file, count := range unclosed {
			a.diagnostics = append(a.diagnostics, Diagnostic{
				Range: Range{
					Start: Position{Line: 0, Character: 0},
					End:   Position{Line: 0, Character: 0},
				},
				Severity: 1, // Error
				Source:   "kickass-ls",
				Message:  fmt.Sprintf("Unclosed #if block (%d unclosed)", count),
				URI:      file,
			})
		}
	}

	// After walking the whole tree, check for unused symbols.
	config := GetLSPConfig()
	if config.WarnUnusedLabels {
		a.diagnostics = append(a.diagnostics, a.checkForUnusedSymbols(a.scope)...)
	}

	return a.diagnostics
}

// Pass 1: Address calculation and label collection
func (a *SemanticAnalyzer) pass1AddressCalculation(statements []Statement) {
	if statements == nil {
		return
	}

	for _, statement := range statements {
		if statement == nil {
			continue
		}

		switch stmt := statement.(type) {
		case *LabelStatement:
			if stmt != nil && stmt.Name != nil {
				// Skip label registration inside macro/function templates
				// Labels in templates are local to the template, not global
				if !a.inMacroOrFunction {
					// Determine if this is a multi-label or regular label
					isMultiLabel := stmt.Token.Type == TOKEN_MULTILABEL

					// Record label with current PC
					symbol := &Symbol{
						Name:    stmt.Name.Value,
						Kind:    Label,
						Address: a.context.CurrentPC,
						Position: Position{
							Line:      stmt.Token.Line - 1,
							Character: stmt.Token.Column - 1,
						},
					}

					qualifiedName := a.context.definedName(normalizeLabel(stmt.Name.Value), stmt.Root)

					if isMultiLabel {
						symbol.Kind = MultiLabel
						symbol.Order = a.context.MultiLabelCount
						a.context.MultiLabelCount++
						// Store in DefinedMultiLabels map (allows multiple instances)
						a.context.DefinedMultiLabels[qualifiedName] = append(
							a.context.DefinedMultiLabels[qualifiedName],
							symbol,
						)
					} else {
						// Store regular label in DefinedLabels map (unique)
						a.context.DefinedLabels[qualifiedName] = symbol
					}
				}
			}
		case *InstructionStatement:
			if stmt != nil {
				// Pass 1: Only calculate address, no enhanced analysis (to avoid duplicate diagnostics)
				a.calculateInstructionAddress(stmt)
			}
		case *BlockStatement:
			leave := a.context.enterBlock(stmt)
			a.pass1AddressCalculation(stmt.Statements)
			leave()
		case *DirectiveStatement:
			if stmt != nil {
				a.processDirectivePass1(stmt) // Use Pass 1 version
				a.context.measureBranches(strings.ToLower(stmt.Token.Literal))
				if stmt.Block != nil && stmt.Block.Statements != nil {
					// Check if this is a macro, function, or pseudocommand (templates, not executable code)
					directiveName := strings.ToLower(stmt.Token.Literal)
					isMacroOrFunction := directiveName == ".macro" || directiveName == ".function" || directiveName == ".pseudocommand"
					isNamespace := directiveName == ".namespace"

					// Set flag to skip PC-based validations in templates
					if isMacroOrFunction {
						a.inMacroOrFunction = true
					}

					// Handle namespace: push namespace context
					if isNamespace && stmt.Name != nil {
						a.context.NamespaceStack = append(a.context.NamespaceStack, a.context.CurrentNamespace)
						if a.context.CurrentNamespace == "" {
							a.context.CurrentNamespace = stmt.Name.Value
						} else {
							a.context.CurrentNamespace = a.context.CurrentNamespace + "." + stmt.Name.Value
						}
					}

					leave := func() {}
					if !isMacroOrFunction && !isNamespace {
						leave = a.context.enterBlock(stmt.Block)
					}

					if directiveName == ".for" {
						// The body is walked once; the remaining iterations are
						// added as a multiple of its size. The parser skips the
						// loop header, so the count is read from the source line.
						pcBefore := a.context.CurrentPC
						a.pass1AddressCalculation(stmt.Block.Statements)
						bodySize := a.context.CurrentPC - pcBefore
						if n := a.forIterationCount(stmt.Token); n > 1 && !a.inMacroOrFunction {
							a.context.CurrentPC += bodySize * int64(n-1)
						}
					} else {
						a.pass1AddressCalculation(stmt.Block.Statements)
					}
					leave()

					// Reset flag after processing block
					if isMacroOrFunction {
						a.inMacroOrFunction = false
					}

					// Pop namespace context
					if isNamespace && len(a.context.NamespaceStack) > 0 {
						a.context.CurrentNamespace = a.context.NamespaceStack[len(a.context.NamespaceStack)-1]
						a.context.NamespaceStack = a.context.NamespaceStack[:len(a.context.NamespaceStack)-1]
					}
				}
			}
		}
	}
}

// Pass 2: Forward reference resolution
func (a *SemanticAnalyzer) pass2ForwardReferenceResolution() {
	defer func(outer string) { a.context.CurrentNamespace = outer }(a.context.CurrentNamespace)
	for _, ref := range a.context.ForwardRefs {
		a.context.CurrentNamespace = ref.Namespace
		var symbol *Symbol
		var found bool

		// Use appropriate lookup based on whether it's a multi-label or regular label
		if ref.IsMultiLabel {
			symbol, found = a.context.lookupMultiLabel(normalizeLabel(ref.SymbolName), ref.Direction, ref.Defined, ref.Skip)
		} else {
			symbol, found = a.context.lookupLabel(normalizeLabel(ref.SymbolName))
		}

		if found {
			if ref.Context == "branch" {
				// Validate branch distance now that we know the label address
				// Use the stored PC from when the branch instruction was processed
				distance := symbol.Address - (ref.PC + 2) // +2 because branches are relative to PC+2
				if distance < -128 || distance > 127 {
					message := fmt.Sprintf("Branch distance %d out of range (-128 to +127)", distance)
					if distance > 0 {
						message = "Forward reference: " + message
					}
					// Create a diagnostic at the reference position
					diagnostic := Diagnostic{
						Severity: SeverityError,
						Range: Range{
							Start: ref.Position,
							End:   Position{Line: ref.Position.Line, Character: ref.Position.Character + len(ref.SymbolName)},
						},
						Message: message,
						Source:  "enhanced-analyzer",
						URI:     ref.URI,
					}
					a.diagnostics = append(a.diagnostics, diagnostic)
				}
			}
		} else {
			// Unresolved forward reference
			diagnostic := Diagnostic{
				Severity: SeverityError,
				Range: Range{
					Start: ref.Position,
					End:   Position{Line: ref.Position.Line, Character: ref.Position.Character + len(ref.SymbolName)},
				},
				Message: fmt.Sprintf("Undefined symbol '%s'", ref.SymbolName),
				Source:  "enhanced-analyzer",
				URI:     ref.URI,
			}
			a.diagnostics = append(a.diagnostics, diagnostic)
		}
	}
}

func (a *SemanticAnalyzer) walkStatements(statements []Statement, currentScope *Scope) {
	for _, statement := range statements {
		a.walkStatement(statement, currentScope)
	}
}

func (a *SemanticAnalyzer) walkStatement(stmt Statement, currentScope *Scope) {
	if stmt == nil {
		return
	}
	switch node := stmt.(type) {
	case *InstructionStatement:
		// Process the instruction for semantic analysis
		a.processInstruction(node)
		if node != nil && node.Operand != nil {
			a.walkExpression(node.Operand, currentScope)
		}
	case *ExpressionStatement:
		if node != nil {
			a.walkExpression(node.Expression, currentScope)
		}
	case *BlockStatement:
		if node.Scope != nil {
			currentScope = node.Scope
		}
		leave := a.context.enterBlock(node)
		a.walkStatements(node.Statements, currentScope)
		leave()
	case *DirectiveStatement:
		// Process the directive for semantic analysis
		a.processDirective(node)
		if node != nil {
			if node.Value != nil {
				a.walkExpression(node.Value, currentScope)
			}
			if node.Block != nil {
				// Check if this is a macro, function, or pseudocommand (templates, not executable code)
				directiveName := strings.ToLower(node.Token.Literal)
				isMacroOrFunction := directiveName == ".macro" || directiveName == ".function" || directiveName == ".pseudocommand"

				// Set flag to skip PC-based validations in templates
				if isMacroOrFunction {
					a.inMacroOrFunction = true
				}

				// Find the child scope that corresponds to this block
				newScope := node.Block.Scope
				if newScope == nil {
					newScope = currentScope // nothing is defined in the block
				}
				leave := func() {}
				if !isMacroOrFunction && directiveName != ".namespace" {
					leave = a.context.enterBlock(node.Block)
				}
				a.walkStatements(node.Block.Statements, newScope)
				leave()

				// Reset flag after processing block
				if isMacroOrFunction {
					a.inMacroOrFunction = false
				}
			}
		}
		// We don't need to walk LabelStatement or others as they don't contain expressions with symbol usages.
	}
}

func (a *SemanticAnalyzer) walkExpression(expr Expression, currentScope *Scope) {
	switch node := expr.(type) {
	case *Identifier:
		if symbol, found := currentScope.FindSymbol(node.Value); found {
			symbol.UsageCount++
			// "block.label" also uses the label that names the block
			if scopeName, _, qualified := strings.Cut(node.Value, "."); qualified {
				if label, found := currentScope.FindSymbol(scopeName); found && label.Kind == Label {
					label.UsageCount++
				}
			}
		}
	case *PrefixExpression:
		if node.Operator == "@" {
			currentScope = a.scope // "@name" is looked up in the root scope
		}
		if node.Right != nil {
			a.walkExpression(node.Right, currentScope)
		}
	case *InfixExpression:
		if node.Left != nil {
			a.walkExpression(node.Left, currentScope)
		}
		if node.Right != nil {
			a.walkExpression(node.Right, currentScope)
		}
	case *GroupedExpression:
		if node.Expression != nil {
			a.walkExpression(node.Expression, currentScope)
		}
	case *ArrayExpression:
		// The values of a data directive, e.g. .byte A, B
		for _, element := range node.Elements {
			a.walkExpression(element, currentScope)
		}
	case *TernaryExpression:
		a.walkExpression(node.Condition, currentScope)
		a.walkExpression(node.Then, currentScope)
		a.walkExpression(node.Else, currentScope)
	case *CallExpression:
		var symbolName string
		if prefixExpr, ok := node.Function.(*PrefixExpression); ok {
			if ident, ok := prefixExpr.Right.(*Identifier); ok {
				symbolName = ident.Value
			}
		} else if ident, ok := node.Function.(*Identifier); ok {
			symbolName = ident.Value
		}

		if symbolName != "" {
			symbol, found := currentScope.FindCallable(symbolName, node.Kind, len(node.Arguments))
			if found {
				symbol.UsageCount++
			} else {
				a.walkExpression(node.Function, currentScope) // mark it as used
				symbol, found = currentScope.FindSymbol(symbolName)
			}
			if node.Kind == PseudoCommand && len(node.Arguments) == 0 && (!found || symbol.Kind != PseudoCommand) {
				a.diagnostics = append(a.diagnostics, Diagnostic{
					Severity: SeverityError,
					Range: Range{
						Start: Position{Line: node.Token.Line - 1, Character: node.Token.Column - 1},
						End:   Position{Line: node.Token.Line - 1, Character: node.Token.Column + 10},
					},
					Message: fmt.Sprintf("Unknown identifier '%s' - not a valid mnemonic, directive, label, or macro call", symbolName),
					Source:  "context-aware-parser",
					URI:     node.Token.File,
				})
			} else if found {
				if symbol.Kind == Macro || symbol.Kind == Function || symbol.Kind == PseudoCommand {
					numArgs := len(node.Arguments)
					numParams := len(symbol.Params)
					missingAllowed := numArgs < numParams
					for i := numArgs; i < numParams; i++ {
						missingAllowed = missingAllowed && symbol.Optional[symbol.Params[i]]
					}
					if numArgs != numParams && !missingAllowed {
						diagnostic := Diagnostic{
							Severity: SeverityWarning,
							Range:    Range{Start: Position{Line: node.Token.Line - 1, Character: node.Token.Column - 1}, End: Position{Line: node.Token.Line - 1, Character: node.Token.Column}},
							Message:  fmt.Sprintf("Incorrect number of arguments for %s '%s'. Expected %d, got %d", symbol.Kind.String(), symbol.Name, numParams, numArgs),
							Source:   "analyzer",
							URI:      node.Token.File,
						}
						a.diagnostics = append(a.diagnostics, diagnostic)
					}
				}
			} else {
				// Check if it's a builtin function from kickass.json
				a.validateBuiltinFunctionCall(symbolName, node.Arguments, node.Token)
			}
		} else {
			a.walkExpression(node.Function, currentScope)
		}

		// Walk each argument expression
		for _, arg := range node.Arguments {
			a.walkExpression(arg, currentScope)
		}
	}
}

// checkForUnusedSymbols recursively traverses the scopes and finds symbols with UsageCount == 0.
func (a *SemanticAnalyzer) checkForUnusedSymbols(scope *Scope) []Diagnostic {
	var diagnostics []Diagnostic

	for _, symbol := range scope.Symbols {
		// Check style violations for all symbols
		a.checkStyleViolations(symbol, Token{
			Line:   symbol.Position.Line + 1,
			Column: symbol.Position.Character + 1,
			File:   symbol.URI,
		})

		// Only warn for certain kinds of symbols. Namespaces, for example, don't need to be explicitly used.
		switch symbol.Kind {
		case Label, Constant, Variable:
			if symbol.UsageCount == 0 {
				diagnostic := Diagnostic{
					Severity: SeverityWarning,
					Range:    Range{Start: symbol.Position, End: Position{Line: symbol.Position.Line, Character: symbol.Position.Character + len(symbol.Name)}},
					Message:  fmt.Sprintf("Unused %s '%s'", symbol.Kind.String(), symbol.Name),
					Source:   "analyzer",
					URI:      symbol.URI,
				}
				diagnostics = append(diagnostics, diagnostic)
			}
		}
	}

	for _, childScope := range scope.Children {
		diagnostics = append(diagnostics, a.checkForUnusedSymbols(childScope)...)
	}

	return diagnostics
}

// Helper methods for enhanced analysis

// addDiagnostic adds a diagnostic to the analyzer
func (a *SemanticAnalyzer) addDiagnostic(severity DiagnosticSeverity, token Token, message string) {
	diagnostic := Diagnostic{
		Severity: severity,
		Range: Range{
			Start: Position{Line: token.Line - 1, Character: token.Column - 1},
			End:   Position{Line: token.Line - 1, Character: token.Column},
		},
		Message: message,
		Source:  "enhanced-analyzer",
		URI:     token.File,
	}
	a.diagnostics = append(a.diagnostics, diagnostic)
}

// addError adds an error diagnostic
func (a *SemanticAnalyzer) addError(token Token, format string, args ...interface{}) {
	a.addDiagnostic(SeverityError, token, fmt.Sprintf(format, args...))
}

// addWarning adds a warning diagnostic
func (a *SemanticAnalyzer) addWarning(token Token, format string, args ...interface{}) {
	a.addDiagnostic(SeverityWarning, token, fmt.Sprintf(format, args...))
}

// addHint adds a hint diagnostic
func (a *SemanticAnalyzer) addHint(token Token, format string, args ...interface{}) {
	a.addDiagnostic(SeverityHint, token, fmt.Sprintf(format, args...))
}

// addInfo adds an info diagnostic
func (a *SemanticAnalyzer) addInfo(token Token, format string, args ...interface{}) {
	a.addDiagnostic(SeverityInfo, token, fmt.Sprintf(format, args...))
}

// Address calculation and PC tracking methods

// indexRegisterName returns "X" or "Y" if the expression is one of the index
// registers, and "" otherwise.
func indexRegisterName(expr Expression) string {
	if ident, ok := expr.(*Identifier); ok {
		switch strings.ToUpper(ident.Value) {
		case "X":
			return "X"
		case "Y":
			return "Y"
		}
	}
	return ""
}

// fitsZeroPage reports whether an operand folds to a value inside the zero page.
func (a *SemanticAnalyzer) fitsZeroPage(expr Expression) bool {
	value, ok := a.evaluateExpression(expr)
	return ok && value >= 0 && value <= 0xFF
}

// addressingModeForOperand derives the addressing mode name that mnemonic.json
// uses from the shape of the parsed operand.
func (a *SemanticAnalyzer) addressingModeForOperand(mnemonic string, operand Expression) string {
	if operand == nil {
		return "Implied"
	}

	// Branches are always relative, whatever the operand looks like.
	if a.isBranchInstruction(mnemonic) {
		return "Relative"
	}

	switch e := operand.(type) {
	case *PrefixExpression:
		switch e.Operator {
		case "#":
			return "Immediate"
		case "<", ">":
			// The high and low byte operators yield a single byte.
			return "Zeropage"
		}
	case *GroupedExpression:
		// ($nn,X) keeps the comma inside the parentheses, ($nn) does not.
		if inner, ok := e.Expression.(*InfixExpression); ok && inner.Operator == "," {
			if indexRegisterName(inner.Right) == "X" {
				return "Indexed-indirect"
			}
		}
		return "Indirect"
	case *InfixExpression:
		if e.Operator == "," {
			// ($nn),Y has the parentheses on the left of the comma.
			if _, ok := e.Left.(*GroupedExpression); ok {
				return "Indirect-indexed"
			}
			base := "Absolute"
			if a.fitsZeroPage(e.Left) {
				base = "Zeropage"
			}
			if reg := indexRegisterName(e.Right); reg != "" {
				return base + "," + reg
			}
			return base
		}
	}

	if a.fitsZeroPage(operand) {
		return "Zeropage"
	}
	return "Absolute"
}

// getInstructionLength returns the byte length of an instruction. The lengths
// come from mnemonic.json, which carries one entry per addressing mode; they
// are not hardcoded here.
func (a *SemanticAnalyzer) getInstructionLength(mnemonic string, operand Expression) int {
	const fallbackLength = 3

	ctx := GetProcessorContext()
	if ctx == nil {
		return fallbackLength
	}

	info := ctx.GetMnemonicInfo(mnemonic)
	if info == nil || len(info.AddressingModes) == 0 {
		return fallbackLength
	}

	wanted := a.addressingModeForOperand(mnemonic, operand)
	for _, mode := range info.AddressingModes {
		if mode.Mode == wanted && mode.Length > 0 {
			return mode.Length
		}
	}

	// Implied and accumulator forms are the same length; ASL for example only
	// lists Accumulator for its operand free form.
	if wanted == "Implied" {
		for _, mode := range info.AddressingModes {
			if mode.Mode == "Accumulator" && mode.Length > 0 {
				return mode.Length
			}
		}
	}

	// A single supported mode leaves nothing to choose.
	if len(info.AddressingModes) == 1 && info.AddressingModes[0].Length > 0 {
		return info.AddressingModes[0].Length
	}

	// Otherwise take the longest form, so the program counter never runs ahead
	// of the real one and branch distances are not underestimated.
	longest := 0
	for _, mode := range info.AddressingModes {
		if mode.Length > longest {
			longest = mode.Length
		}
	}
	if longest > 0 {
		return longest
	}
	return fallbackLength
}

// isBranchInstruction checks if a mnemonic is a branch instruction
// Uses ProcessorContext to check mnemonic type from mnemonic.json
func (a *SemanticAnalyzer) isBranchInstruction(mnemonic string) bool {
	if ctx := GetProcessorContext(); ctx != nil {
		mnemonicInfo := ctx.GetMnemonicInfo(strings.ToUpper(mnemonic))
		if mnemonicInfo != nil {
			return mnemonicInfo.Type == "Branch"
		}
	}
	return false
}

// isJumpInstruction checks if the mnemonic is a jump or call instruction
// Uses ProcessorContext to check mnemonic type from mnemonic.json
func (a *SemanticAnalyzer) isJumpInstruction(mnemonic string) bool {
	if ctx := GetProcessorContext(); ctx != nil {
		mnemonicInfo := ctx.GetMnemonicInfo(strings.ToUpper(mnemonic))
		if mnemonicInfo != nil {
			return mnemonicInfo.Type == "Jump"
		}
	}
	return false
}

// calculateInstructionAddress only calculates instruction length and updates PC (Pass 1)
func (a *SemanticAnalyzer) calculateInstructionAddress(node *InstructionStatement) {
	if node == nil || a.context == nil || node.Token.Literal == "" {
		return
	}

	mnemonic := strings.ToUpper(node.Token.Literal)
	length := a.getInstructionLength(mnemonic, node.Operand)
	if strings.HasPrefix(node.Extension, "a") {
		length = 3 // forced to one of the absolute modes
	}

	// Check for zero page optimization opportunities (doesn't create duplicates)
	if node.Operand != nil && node.Extension == "" {
		a.checkZeroPageOptimization(mnemonic, node.Operand, node.Token)
	}

	// Validate branch distance for backward branches (Pass 1)
	// Forward branches will be validated in Pass 2
	if a.isBranchInstruction(mnemonic) && node.Operand != nil && !a.inMacroOrFunction {
		a.validateBranchDistancePass1(node.Operand, node.Token)
	}

	// Update program counter (but not inside templates)
	if !a.inMacroOrFunction {
		a.context.CurrentPC += int64(length)
	}
}

// processInstruction handles instruction processing (Pass 3 - no PC tracking)
func (a *SemanticAnalyzer) processInstruction(node *InstructionStatement) {
	if node == nil || a.context == nil || node.Token.Literal == "" {
		return
	}

	mnemonic := strings.ToUpper(node.Token.Literal)
	// Debug: Log instruction processing to help debug semantic analysis
	log.Debug("Processing instruction: %s", mnemonic)

	// NOTE: PC tracking is done in Pass 1 (pass1AddressCalculation)
	// Pass 3 is for usage analysis and validation only - NO PC tracking here!

	// Branch distance validation is done in Pass 2 (forward reference resolution)
	// where all labels are known and PCs are correct. Skip it in Pass 3.

	// Check for undefined symbols in jump/call instructions
	if a.isJumpInstruction(mnemonic) && node.Operand != nil {
		a.validateJumpTarget(node.Operand, node.Token)
	}

	// Check for undefined symbols in all instructions (general validation)
	if node.Operand != nil {
		a.validateOperandSymbols(node.Operand, node.Token)
	}

	// Check for illegal opcodes
	a.checkIllegalOpcode(mnemonic, node.Token)

	// Check for magic numbers (Zero Page optimization is handled in Pass 1)
	if node.Operand != nil {
		a.checkMagicNumbers(node.Operand, node.Token)
	}

	// Check for 6502 hardware bugs
	a.check6502HardwareBugs(mnemonic, node.Operand, node.Token)

	// Analyze memory access patterns (stack area, I/O, ROM)
	if node.Operand != nil {
		a.checkMemoryAccess(mnemonic, node.Operand, node.Token)
	}
}

// validateBranchDistancePass1 checks if branch distance is within 6502 limits (Pass 1)
// This validates backward branches and creates forward references for forward branches
func (a *SemanticAnalyzer) validateBranchDistancePass1(operand Expression, token Token) {
	config := GetLSPConfig()

	// Check if branch distance validation is enabled
	if !config.BranchDistanceValidation.Enabled || !config.BranchDistanceValidation.ShowWarnings {
		return
	}

	// Skip branch validation inside macro/function templates
	// Macros and functions are templates, not executable code
	if a.inMacroOrFunction {
		return
	}

	if operand == nil || a.context == nil {
		return
	}

	if ident, ok := operand.(*Identifier); ok {
		// Check if this is a multi-label reference (token type is TOKEN_MULTILABEL_FWD or TOKEN_MULTILABEL_BACK)
		isMultiLabel := ident.Token.Type == TOKEN_MULTILABEL_FWD || ident.Token.Type == TOKEN_MULTILABEL_BACK

		if isMultiLabel {
			// Extract direction from token type
			var direction rune
			if ident.Token.Type == TOKEN_MULTILABEL_FWD {
				direction = '+'
			} else {
				direction = '-'
			}

			// Try to find the multi-label instance
			skip := multiLabelSkipCount(ident.Token.Literal)
			if symbol, found := a.context.lookupMultiLabel(normalizeLabel(ident.Value), direction, a.context.MultiLabelCount, skip); found {
				// Calculate branch distance
				distance := symbol.Address - (a.context.CurrentPC + 2)
				if distance < -128 || distance > 127 {
					a.addError(token, "Branch distance %d out of range (-128 to +127)", distance)
				}
			} else {
				// Add forward reference for later resolution (only for forward multi-labels)
				if direction == '+' {
					a.context.ForwardRefs = append(a.context.ForwardRefs, ForwardReference{
						SymbolName:   ident.Value,
						Position:     Position{Line: token.Line - 1, Character: token.Column - 1},
						Context:      "branch",
						PC:           a.context.CurrentPC,
						URI:          token.File,
						IsMultiLabel: true,
						Direction:    direction,
						Skip:         skip,
						Defined:      a.context.MultiLabelCount,
						Namespace:    a.context.CurrentNamespace,
					})
				} else {
					// Backward multi-label not found - error
					a.addError(token, "Multi-label '!%s-' not found before this position", ident.Value)
				}
			}
		} else {
			// Regular label lookup. A label further out may still be hidden by one
			// that follows in the current scope, so only the latter is final here.
			if symbol, found := a.context.DefinedLabels[a.context.getQualifiedLabelName(normalizeLabel(ident.Value))]; found {
				// Calculate branch distance (branch instruction PC + 2 is the base)
				distance := symbol.Address - (a.context.CurrentPC + 2)
				if distance < -128 || distance > 127 {
					a.addError(token, "Branch distance %d out of range (-128 to +127)", distance)
				}
			} else {
				// Add forward reference for later resolution
				a.context.ForwardRefs = append(a.context.ForwardRefs, ForwardReference{
					SymbolName: ident.Value,
					Position:   Position{Line: token.Line - 1, Character: token.Column - 1},
					Context:    "branch",
					PC:         a.context.CurrentPC, // Store the PC where the branch instruction is
					URI:        token.File,
					Namespace:  a.context.CurrentNamespace,
				})
			}
		}
	}
}

// validateJumpTarget checks for undefined symbols in jump/call instructions
func (a *SemanticAnalyzer) validateJumpTarget(operand Expression, token Token) {
	if ident, ok := operand.(*Identifier); ok {
		// Use namespace-aware label lookup
		if _, found := a.context.lookupLabel(normalizeLabel(ident.Value)); !found {
			// Symbol not found, check if it might be a forward reference
			// Add forward reference for later resolution
			a.context.ForwardRefs = append(a.context.ForwardRefs, ForwardReference{
				SymbolName: ident.Value,
				Position:   Position{Line: token.Line - 1, Character: token.Column - 1},
				Context:    "jump",
				PC:         a.context.CurrentPC,
				URI:        token.File,
			})
		}
	}
}

// validateOperandSymbols checks for undefined symbols in any instruction operand
func (a *SemanticAnalyzer) validateOperandSymbols(operand Expression, token Token) {
	a.validateSymbolsInExpression(operand, token)
}

// validateSymbolsInExpression recursively validates symbols in expressions
func (a *SemanticAnalyzer) validateSymbolsInExpression(expr Expression, token Token) {
	if expr == nil || a.context == nil {
		return
	}

	switch e := expr.(type) {
	case *Identifier:
		// Skip if this is a memory register (starts with $)
		if strings.HasPrefix(e.Value, "$") {
			return
		}

		// Check if symbol is defined - use namespace-aware lookup
		if _, found := a.context.lookupLabel(normalizeLabel(e.Value)); !found {
			// Create forward reference for later resolution
			a.context.ForwardRefs = append(a.context.ForwardRefs, ForwardReference{
				SymbolName: e.Value,
				Position:   Position{Line: token.Line - 1, Character: token.Column - 1},
				Context:    "operand",
				PC:         a.context.CurrentPC,
				URI:        token.File,
			})
		}
	case *PrefixExpression:
		// Check the right operand (e.g., in "#symbol", ">symbol", "<symbol")
		if e.Right != nil {
			a.validateSymbolsInExpression(e.Right, token)
		}
	case *InfixExpression:
		// Check both left and right operands (e.g., in "symbol+1")
		if e.Left != nil {
			a.validateSymbolsInExpression(e.Left, token)
		}
		if e.Right != nil {
			a.validateSymbolsInExpression(e.Right, token)
		}
	case *GroupedExpression:
		// The parentheses are kept in the tree now, so recurse through them or
		// symbols inside an indirect operand are never checked.
		if e.Expression != nil {
			a.validateSymbolsInExpression(e.Expression, token)
		}
	case *TernaryExpression:
		a.validateSymbolsInExpression(e.Condition, token)
		a.validateSymbolsInExpression(e.Then, token)
		a.validateSymbolsInExpression(e.Else, token)
	}
}

// processDirective handles directive processing (.pc, .byte, etc.)
// Pass parameter: true = Pass 1, false = Pass 3
func (a *SemanticAnalyzer) processDirective(node *DirectiveStatement) {
	a.processDirectiveWithPass(node, false) // Default to Pass 3 for backwards compatibility
}

// processDirectivePass1 handles directive processing in Pass 1 only
func (a *SemanticAnalyzer) processDirectivePass1(node *DirectiveStatement) {
	a.processDirectiveWithPass(node, true)
}

// processDirectiveWithPass handles directive processing with pass awareness
func (a *SemanticAnalyzer) processDirectiveWithPass(node *DirectiveStatement, isPass1 bool) {
	if node == nil {
		log.Debug("processDirective: node is nil")
		return
	}
	if node.Name == nil {
		log.Debug("processDirective: node.Name is nil, token=%s", node.Token.Literal)
		directive := strings.ToLower(node.Token.Literal)

		// Special handling for data directives like .byte and .word that don't have names
		if directive == ".byte" || directive == ".word" {
			log.Debug("processDirective: handling data directive %s without name", directive)
			if isPass1 {
				a.processDataDirective(node)
			}
			return
		}

		// Preprocessor statements without arguments (#importonce, #else, #endif)
		// Fall through to the main switch block for processing
		if strings.HasPrefix(directive, "#") && a.context != nil {
			switch directive {
			case "#importonce":
				// No special diagnostic needed for now
				log.Debug("processDirective: #importonce at line %d", node.Token.Line)
			case "#if":
				// A condition that is not a plain symbol leaves Name nil, so
				// the depth has to be tracked here as well.
				if isPass1 {
					a.context.OpenIfs = append(a.context.OpenIfs, node.Token.File)
					log.Debug("processDirective #if: depth now %d", len(a.context.OpenIfs))
				}
			case "#elif":
				if isPass1 && len(a.context.OpenIfs) == 0 {
					a.addError(node.Token, "#elif without matching #if")
				}
			case "#else":
				if isPass1 {
					if len(a.context.OpenIfs) == 0 {
						a.addError(node.Token, "#else without matching #if")
					}
				}
			case "#endif":
				if isPass1 {
					if len(a.context.OpenIfs) == 0 {
						a.addError(node.Token, "#endif without matching #if")
					} else {
						a.context.closeIf(node.Token.File)
						log.Debug("processDirective #endif: depth now %d", len(a.context.OpenIfs))
					}
				}
			}
			return
		}
		return
	}
	if a.context == nil {
		log.Debug("processDirective: context is nil")
		return
	}

	directive := strings.ToLower(node.Token.Literal)
	nameValue := ""
	if node.Name != nil {
		nameValue = node.Name.Value
	}
	log.Debug("processDirective: directive=%s, name=%s, pass1=%v", directive, nameValue, isPass1)

	switch directive {
	case "#if":
		// Conditional compilation - track in Pass 1
		if isPass1 {
			a.context.OpenIfs = append(a.context.OpenIfs, node.Token.File)
			log.Debug("processDirective #if: depth now %d", len(a.context.OpenIfs))
		}
	case "#elif":
		// Chained conditional - validate we're inside an #if block
		if isPass1 {
			if len(a.context.OpenIfs) == 0 {
				a.addError(node.Token, "#elif without matching #if")
			}
		}
	case "#else":
		// Alternative block - validate we're inside an #if block
		if isPass1 {
			if len(a.context.OpenIfs) == 0 {
				a.addError(node.Token, "#else without matching #if")
			}
		}
	case "#endif":
		// Close conditional block
		if isPass1 {
			if len(a.context.OpenIfs) == 0 {
				a.addError(node.Token, "#endif without matching #if")
			} else {
				a.context.closeIf(node.Token.File)
				log.Debug("processDirective #endif: depth now %d", len(a.context.OpenIfs))
			}
		}
	case "#define":
		// Define directive - ONLY process in Pass 1
		if isPass1 && node.Name != nil {
			symbolName := normalizeLabel(node.Name.Value)

			// Check if already defined
			if _, exists := a.context.DefinedSymbols[symbolName]; exists {
				a.addWarning(node.Token, "Symbol '%s' is already defined", node.Name.Value)
			} else {
				// Add to defined symbols table
				a.context.DefinedSymbols[symbolName] = true
				log.Debug("processDirective #define: defined symbol '%s'", node.Name.Value)
			}
		}
	case "#undef":
		// Undefine directive - ONLY process in Pass 1
		if isPass1 && node.Name != nil {
			// Kick Assembler accepts a symbol that is not defined
			delete(a.context.DefinedSymbols, normalizeLabel(node.Name.Value))
			log.Debug("processDirective #undef: undefined symbol '%s'", node.Name.Value)
		}
	case ".encoding":
		// Encoding directive - validate encoding name (ONLY in Pass 1 to avoid duplicate warnings)
		if !isPass1 {
			return
		}
		if node.Value != nil {
			if strLit, ok := node.Value.(*StringLiteral); ok {
				valid := directiveValues(".encoding")
				if len(valid) > 0 && !containsFold(valid, strLit.Value) {
					a.addWarning(node.Token, "Unknown encoding '%s'. Valid encodings: %s",
						strLit.Value, strings.Join(valid, ", "))
				}
			}
		}
	case ".import":
		// Import directive - validate import type and file existence
		if node.Value != nil {
			// Extract import type and filename from ArrayExpression
			if arrayExpr, ok := node.Value.(*ArrayExpression); ok && len(arrayExpr.Elements) >= 2 {
				// First element: import type (binary/c64/text only for .import)
				var importType string
				if typeIdent, ok := arrayExpr.Elements[0].(*Identifier); ok {
					importType = strings.ToLower(typeIdent.Value)
				}

				// Second element: filename
				var filename string
				if fileStr, ok := arrayExpr.Elements[1].(*StringLiteral); ok {
					filename = fileStr.Value
				}

				// Import type validation is already done in parser, no need to duplicate here

				// Check if file exists (relative to workspace root or absolute)
				if filename != "" {
					// TODO: In future, add file existence check
					// For now, just log the import
					log.Debug("processDirective .import: type=%s, file=%s", importType, filename)
				}
			}
		}
	case ".function":
		// Function directive - check for .return statement (only in Pass 1)
		if isPass1 && node.Name != nil && node.Block != nil {
			hasReturn := a.blockHasReturnStatement(node.Block)
			if !hasReturn {
				a.addWarning(node.Token, "Function '%s' has no .return statement, the returned value will be null", node.Name.Value)
			}
			log.Debug("processDirective .function: name=%s, hasReturn=%v", node.Name.Value, hasReturn)
		}
	case ".macro":
		// Macro directive - validate parameters and usage (only in Pass 1)
		if isPass1 && node.Name != nil {
			log.Debug("processDirective .macro: name=%s, params=%d", node.Name.Value, len(node.Parameters))
		}
	case ".pc", "*", "*=":
		// Set program counter (ONLY in Pass 1)
		if isPass1 && node.Value != nil {
			if addr, ok := a.evaluateExpression(node.Value); ok {
				a.context.CurrentPC = addr
			}
		}
	case ".segmentdef":
		// Declare a segment. Its start address matters for labels inside it:
		// in particular a virtual zero page segment gives its labels $00xx
		// addresses, which makes operands using them zero page sized.
		if isPass1 {
			a.defineSegment(node)
		}
	case ".segment":
		// Switch the active segment, saving the PC of the one being left.
		if isPass1 {
			a.switchSegment(node)
		}
	case ".const", "const":
		// Constant definition - add to symbol table
		if node.Name != nil && node.Value != nil {
			symbol := &Symbol{
				Name:     node.Name.Value,
				Kind:     Constant,
				Position: Position{Line: node.Name.Token.Line - 1, Character: node.Name.Token.Column - 1},
			}

			// Try to evaluate the constant value
			addr, evaluated := a.evaluateExpression(node.Value)
			log.Debug("processDirective .const: name=%s, addr=%d, evaluated=%v", node.Name.Value, addr, evaluated)
			if evaluated {
				symbol.Address = addr
				symbol.Value = fmt.Sprintf("$%04X", addr)

				// Check for potential range issues based on variable name
				name := strings.ToLower(node.Name.Value)
				if strings.Contains(name, "byte") && (addr < 0 || addr > 255) {
					log.Debug("processDirective .const: ADDING BYTE WARNING for %s, addr=%d", node.Name.Value, addr)
					a.addWarning(node.Token, "Constant '%s' value $%X out of byte range ($0-$FF)", node.Name.Value, addr)
				} else if strings.Contains(name, "word") && (addr < 0 || addr > 65535) {
					log.Debug("processDirective .const: ADDING WORD WARNING for %s, addr=%d", node.Name.Value, addr)
					a.addWarning(node.Token, "Constant '%s' value $%X out of word range ($0-$FFFF)", node.Name.Value, addr)
				}
			} else {
				log.Debug("processDirective .const: evaluateExpression returned -1 for %s", node.Name.Value)
			}

			// Add to symbol table with namespace prefix
			qualifiedName := a.context.definedName(normalizeLabel(node.Name.Value), node.Root)
			a.context.DefinedLabels[qualifiedName] = symbol
		}
	case ".var", "var":
		// Variable definition - add to symbol table
		if node.Name != nil && node.Value != nil {
			symbol := &Symbol{
				Name:     node.Name.Value,
				Kind:     Variable,
				Position: Position{Line: node.Name.Token.Line - 1, Character: node.Name.Token.Column - 1},
			}

			// Try to evaluate the variable value
			addr, evaluated := a.evaluateExpression(node.Value)
			log.Debug("processDirective .var: name=%s, addr=%d, evaluated=%v", node.Name.Value, addr, evaluated)
			if evaluated {
				symbol.Address = addr
				symbol.Value = fmt.Sprintf("$%04X", addr)

				// Check for potential range issues based on variable name
				name := strings.ToLower(node.Name.Value)
				if strings.Contains(name, "byte") && (addr < 0 || addr > 255) {
					log.Debug("processDirective .const: ADDING BYTE WARNING for %s, addr=%d", node.Name.Value, addr)
					a.addWarning(node.Token, "Constant '%s' value $%X out of byte range ($0-$FF)", node.Name.Value, addr)
				} else if strings.Contains(name, "word") && (addr < 0 || addr > 65535) {
					log.Debug("processDirective .const: ADDING WORD WARNING for %s, addr=%d", node.Name.Value, addr)
					a.addWarning(node.Token, "Constant '%s' value $%X out of word range ($0-$FFFF)", node.Name.Value, addr)
				}
			} else {
				log.Debug("processDirective .const: evaluateExpression returned -1 for %s", node.Name.Value)
			}

			// Add to symbol table with namespace prefix
			qualifiedName := a.context.definedName(normalizeLabel(node.Name.Value), node.Root)
			a.context.DefinedLabels[qualifiedName] = symbol
		}
	case ".label", "label":
		// Label definition with value - add to symbol table
		if node.Name != nil && node.Value != nil {
			symbol := &Symbol{
				Name:     node.Name.Value,
				Kind:     Label,
				Position: Position{Line: node.Name.Token.Line - 1, Character: node.Name.Token.Column - 1},
			}

			// Try to evaluate the label value
			addr, evaluated := a.evaluateExpression(node.Value)
			if evaluated {
				symbol.Address = addr
				symbol.Value = fmt.Sprintf("$%04X", addr)
			}

			// Add to symbol table with namespace prefix
			qualifiedName := a.context.definedName(normalizeLabel(node.Name.Value), node.Root)
			a.context.DefinedLabels[qualifiedName] = symbol
		}
	case ".byte", ".byt":
		// One byte per value in the list
		log.Debug("processDirective .byte: node.Value type=%T, value=%+v", node.Value, node.Value)
		if !isPass1 {
			a.checkDataValues(node.Value, "byte", -128, 255)
		}
		// Update PC only in Pass 1 and not inside templates
		if isPass1 && !a.inMacroOrFunction {
			a.context.CurrentPC += dataValueCount(node.Value)
		}
	case ".word", ".wo":
		// Two bytes per value in the list
		log.Debug("processDirective .word: node.Value type=%T, value=%+v", node.Value, node.Value)
		if !isPass1 {
			a.checkDataValues(node.Value, "word", -32768, 65535)
		}
		// Update PC only in Pass 1 and not inside templates
		if isPass1 && !a.inMacroOrFunction {
			a.context.CurrentPC += 2 * dataValueCount(node.Value)
		}
	case ".text", ".tx":
		// One byte per character of the string
		if isPass1 && !a.inMacroOrFunction {
			a.context.CurrentPC += textByteCount(node.Value)
		}
	case ".fill":
		// Fill directive: .fill count, value
		// Syntax: .fill <count>, <value>
		// Updates PC by count bytes (ONLY in Pass 1)
		if isPass1 && node.Value != nil {
			// node.Value should be an expression or array with count and value
			// For now, try to evaluate it as count
			if arrayExpr, ok := node.Value.(*ArrayExpression); ok && len(arrayExpr.Elements) > 0 {
				// First element is the count
				count, ok := a.evaluateExpression(arrayExpr.Elements[0])
				if len(arrayExpr.Elements) > 1 {
					// ".fill 4, [1, 2]" repeats the whole list
					if list, isList := arrayExpr.Elements[1].(*ArrayExpression); isList {
						count *= int64(len(list.Elements))
					}
				}
				if ok && count > 0 && !a.inMacroOrFunction {
					log.Debug("processDirective .fill: count=%d, updating PC from %d to %d",
						count, a.context.CurrentPC, a.context.CurrentPC+count)
					a.context.CurrentPC += count
				}
			} else {
				// Try to evaluate as single expression (count only)
				count, ok := a.evaluateExpression(node.Value)
				if ok && count > 0 && !a.inMacroOrFunction {
					log.Debug("processDirective .fill: count=%d, updating PC from %d to %d",
						count, a.context.CurrentPC, a.context.CurrentPC+count)
					a.context.CurrentPC += count
				}
			}
		}
	case ".if":
		// Conditional compilation directive
		a.processIfDirective(node)
	case ".ifdef":
		// Ifdef directive
		log.Debug("processDirective: .ifdef not implemented yet")
	case ".ifndef":
		// Ifndef directive
		log.Debug("processDirective: .ifndef not implemented yet")
	}
}

// segmentNameValue reads the name of a segment from an Identifier or a string.
func segmentNameValue(expr Expression) (string, bool) {
	switch e := expr.(type) {
	case *Identifier:
		return e.Value, true
	case *StringLiteral:
		return e.Value, true
	}
	return "", false
}

// defineSegment handles .segmentdef Name [start=$..., virtual]. Options the
// analyzer has no use for (align, max, startAfter, ...) are left alone.
func (a *SemanticAnalyzer) defineSegment(node *DirectiveStatement) {
	if a.context == nil || node == nil || node.Value == nil {
		return
	}

	var nameExpr Expression = node.Value
	var options []Expression
	if list, ok := node.Value.(*ArrayExpression); ok && len(list.Elements) > 0 {
		nameExpr = list.Elements[0]
		if len(list.Elements) > 1 {
			if opts, ok := list.Elements[1].(*ArrayExpression); ok {
				options = opts.Elements
			} else {
				options = []Expression{list.Elements[1]}
			}
		}
	}

	name, ok := segmentNameValue(nameExpr)
	if !ok || name == "" {
		return
	}

	seg := &Segment{Start: a.context.CurrentPC, PC: a.context.CurrentPC}
	for _, option := range options {
		switch opt := option.(type) {
		case *Identifier:
			if strings.EqualFold(opt.Value, "virtual") {
				seg.Virtual = true
			}
		case *InfixExpression:
			if opt.Operator != "=" {
				continue
			}
			key, ok := opt.Left.(*Identifier)
			if !ok || !strings.EqualFold(key.Value, "start") {
				continue
			}
			if start, ok := a.evaluateExpression(opt.Right); ok {
				seg.Start = start
				seg.PC = start
			}
		}
	}
	a.context.Segments[name] = seg
}

// switchSegment handles .segment Name. Each segment keeps its own PC, so
// returning to Default or to an earlier segment resumes where it stopped.
func (a *SemanticAnalyzer) switchSegment(node *DirectiveStatement) {
	if a.context == nil || node == nil || node.Value == nil {
		return
	}
	nameExpr := node.Value
	if list, ok := nameExpr.(*ArrayExpression); ok && len(list.Elements) > 0 {
		nameExpr = list.Elements[0] // followed by a description or options
	}
	name, ok := segmentNameValue(nameExpr)
	if !ok || name == "" {
		return
	}

	if current, ok := a.context.Segments[a.context.CurrentSegment]; ok {
		current.PC = a.context.CurrentPC
	}
	seg, ok := a.context.Segments[name]
	if !ok {
		a.defineSegment(node)
		seg = a.context.Segments[name]
	}
	a.context.CurrentSegment = name
	a.context.CurrentPC = seg.PC
}

// dataValueCount returns how many values a data directive holds. Comma
// separated lists arrive as an ArrayExpression; a single value does not.
func dataValueCount(value Expression) int64 {
	if value == nil {
		return 0
	}
	if array, ok := value.(*ArrayExpression); ok {
		return int64(len(array.Elements))
	}
	return 1
}

// textByteCount returns the number of bytes a .text directive emits. Only the
// literal length is known here; encodings that change the byte count are not
// modelled.
func textByteCount(value Expression) int64 {
	switch v := value.(type) {
	case nil:
		return 0
	case *StringLiteral:
		return int64(len(v.Value))
	case *ArrayExpression:
		var total int64
		for _, element := range v.Elements {
			total += textByteCount(element)
		}
		return total
	}
	return 1
}

// forIterationCount reads the iteration count out of a .for header, e.g.
// ".for (var i = 0; i < 100; i++)" yields 100. The parser skips the header, so
// the source line is used. Returns 0 when no count can be determined.
func (a *SemanticAnalyzer) forIterationCount(token Token) int {
	lines := a.documentLines[token.File]
	idx := token.Line - 1
	if idx < 0 || idx >= len(lines) {
		return 0
	}

	matches := forBoundRegex.FindStringSubmatch(lines[idx])
	if len(matches) < 3 {
		return 0
	}

	count, err := strconv.Atoi(matches[2])
	if err != nil {
		return 0
	}
	if matches[1] == "<=" {
		count++
	}
	return count
}

// forBoundRegex matches the upper bound of a counting .for loop for any loop
// variable name, not just "i".
var forBoundRegex = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*\s*(<=|<)\s*([0-9]+)`)

// evaluateExpression attempts to fold an expression to a numeric value. The
// second result reports whether that succeeded; -1 used to double as the
// failure marker, which made every expression that legitimately evaluates to
// -1 (".const OFFSET = 0-1", ".byte -1", "abs(-1)") look unevaluable.
func (a *SemanticAnalyzer) evaluateExpression(expr Expression) (int64, bool) {
	if expr == nil || a.context == nil {
		return 0, false
	}

	switch e := expr.(type) {
	case *IntegerLiteral:
		if e != nil {
			return e.Value, true
		}
	case *Identifier:
		if e != nil && a.context.DefinedLabels != nil {
			// Use namespace-aware label lookup
			if symbol, found := a.context.lookupLabel(normalizeLabel(e.Value)); found {
				return symbol.Address, true
			}
		}
	case *PrefixExpression:
		if e != nil {
			// Immediate addressing is a value, not an address. Reporting it as
			// unevaluable is what keeps zero page hints off "lda #$01".
			if e.Operator == "#" {
				return 0, false
			}
			if e.Operator == "-" {
				if val, ok := a.evaluateExpression(e.Right); ok {
					return -val, true
				}
			}
			if e.Operator == "<" {
				// Low byte
				if val, ok := a.evaluateExpression(e.Right); ok {
					return val & 0xFF, true
				}
			}
			if e.Operator == ">" {
				// High byte
				if val, ok := a.evaluateExpression(e.Right); ok {
					return (val >> 8) & 0xFF, true
				}
			}
		}
	case *InfixExpression:
		if e != nil {
			left, leftOK := a.evaluateExpression(e.Left)
			right, rightOK := a.evaluateExpression(e.Right)
			// Only proceed if both operands are evaluable
			if leftOK && rightOK {
				switch e.Operator {
				case "+":
					return left + right, true
				case "-":
					return left - right, true
				case "*":
					return left * right, true
				case "/":
					if right != 0 {
						return left / right, true
					}
					return 0, false // division by zero
				case "%":
					if right != 0 {
						return left % right, true
					}
					return 0, false
				case "<<":
					return left << right, true
				case ">>":
					return left >> right, true
				case "&":
					return left & right, true
				case "|":
					return left | right, true
				case "^":
					return left ^ right, true
				}
			}
		}
	case *GroupedExpression:
		if e != nil && e.Expression != nil {
			// Evaluate the grouped expression
			return a.evaluateExpression(e.Expression)
		}
	case *TernaryExpression:
		if e != nil {
			if cond, ok := a.evaluateExpression(e.Condition); ok {
				if cond != 0 {
					return a.evaluateExpression(e.Then)
				}
				return a.evaluateExpression(e.Else)
			}
		}
	case *CallExpression:
		if e != nil {
			// Basic builtin function evaluation
			if ident, ok := e.Function.(*Identifier); ok {
				return a.evaluateBuiltinFunction(ident.Value, e.Arguments)
			}
		}
	}
	return 0, false // Cannot evaluate
}

// evaluateBuiltinFunction attempts to evaluate a builtin function call
func (a *SemanticAnalyzer) evaluateBuiltinFunction(name string, args []Expression) (int64, bool) {
	switch name {
	case "abs":
		if len(args) == 1 {
			if val, ok := a.evaluateExpression(args[0]); ok {
				if val < 0 {
					return -val, true
				}
				return val, true
			}
		}
	case "min":
		if len(args) == 2 {
			val1, ok1 := a.evaluateExpression(args[0])
			val2, ok2 := a.evaluateExpression(args[1])
			if ok1 && ok2 {
				if val1 < val2 {
					return val1, true
				}
				return val2, true
			}
		}
	case "max":
		if len(args) == 2 {
			val1, ok1 := a.evaluateExpression(args[0])
			val2, ok2 := a.evaluateExpression(args[1])
			if ok1 && ok2 {
				if val1 > val2 {
					return val1, true
				}
				return val2, true
			}
		}
	case "mod":
		if len(args) == 2 {
			val1, ok1 := a.evaluateExpression(args[0])
			val2, ok2 := a.evaluateExpression(args[1])
			if ok1 && ok2 && val2 != 0 {
				return val1 % val2, true
			}
		}
	case "floor":
		if len(args) == 1 {
			if val, ok := a.evaluateExpression(args[0]); ok {
				// For integer values, floor is identity
				return val, true
			}
		}
		// sin, cos, sqrt and friends need floating point support and are not
		// folded here.
	}
	return 0, false
}

// validateBuiltinFunctionCall validates a builtin function call against kickass.json
func (a *SemanticAnalyzer) validateBuiltinFunctionCall(functionName string, args []Expression, token Token) {
	// Access builtin functions from server.go
	for _, fn := range GetBuiltinFunctions() {
		if fn.Name == functionName {
			// Found the function, now validate parameter count
			// Parse signature to get expected parameter count
			expectedParams := a.parseBuiltinFunctionSignature(fn.Signature)
			actualParams := len(args)

			if actualParams != expectedParams {
				diagnostic := Diagnostic{
					Severity: SeverityWarning,
					Range:    Range{Start: Position{Line: token.Line - 1, Character: token.Column - 1}, End: Position{Line: token.Line - 1, Character: token.Column}},
					Message:  fmt.Sprintf("Incorrect number of arguments for builtin function '%s'. Expected %d, got %d", functionName, expectedParams, actualParams),
					Source:   "analyzer",
					URI:      token.File,
				}
				a.diagnostics = append(a.diagnostics, diagnostic)
			}
			return // Function found and validated
		}
	}
	// Function not found in builtins - this will be handled as undefined symbol elsewhere
}

// parseBuiltinFunctionSignature extracts parameter count from function signature
func (a *SemanticAnalyzer) parseBuiltinFunctionSignature(signature string) int {
	// Simple parsing for signatures like "sin(angle)" -> 1 parameter
	// "min(a, b)" -> 2 parameters, "random()" -> 0 parameters
	if !strings.Contains(signature, "(") {
		return 0
	}

	// Extract content between parentheses
	start := strings.Index(signature, "(")
	end := strings.Index(signature, ")")
	if start == -1 || end == -1 || end <= start {
		return 0
	}

	params := strings.TrimSpace(signature[start+1 : end])
	if params == "" {
		return 0
	}

	// Count comma-separated parameters
	return len(strings.Split(params, ","))
}

// Quick Wins Implementation

// checkIllegalOpcode warns about illegal 6502 opcodes
func (a *SemanticAnalyzer) checkIllegalOpcode(mnemonic string, token Token) {
	config := GetLSPConfig()

	// Check if illegal opcode detection is enabled
	if !config.IllegalOpcodeDetection.Enabled || !config.IllegalOpcodeDetection.ShowWarnings {
		return
	}

	// Check if this mnemonic is marked as illegal in mnemonic.json
	if isIllegalMnemonic(mnemonic) {
		a.addWarning(token, "'%s' is an undocumented/illegal opcode - may not work on all systems", mnemonic)
	}
}

// directiveValues returns the operands a directive accepts, as declared in
// kickass.json. Empty when the directive takes free-form operands.
func directiveValues(directive string) []string {
	ctx := GetProcessorContext()
	if ctx == nil {
		return nil
	}
	info := ctx.GetDirectiveInfo(directive)
	if info == nil {
		return nil
	}
	return info.Values
}

// containsFold reports whether the list holds the value, ignoring case.
func containsFold(list []string, value string) bool {
	for _, entry := range list {
		if strings.EqualFold(entry, value) {
			return true
		}
	}
	return false
}

// isIllegalMnemonic checks if a mnemonic is marked as "Illegal" type in the loaded mnemonic data
func isIllegalMnemonic(mnemonic string) bool {
	for _, m := range mnemonics {
		if m.Mnemonic == mnemonic && m.Type == "Illegal" {
			return true
		}
	}
	return false
}

// checkZeroPageOptimization suggests zero page addressing optimizations
func (a *SemanticAnalyzer) checkZeroPageOptimization(mnemonic string, operand Expression, token Token) {
	config := GetLSPConfig()
	log.Debug("checkZeroPageOptimization: mnemonic=%s, token=%s", mnemonic, token.Literal)

	// Check if zero page optimization is enabled
	if !config.ZeroPageOptimization.Enabled || !config.ZeroPageOptimization.ShowHints {
		log.Debug("Zero page optimization disabled: enabled=%v, showHints=%v", config.ZeroPageOptimization.Enabled, config.ZeroPageOptimization.ShowHints)
		return
	}

	// FIRST: Check if operand is nil
	if operand == nil {
		return
	}

	// CRITICAL: Check for immediate addressing by examining the original token literal
	// Immediate addressing like "lda #$01" uses # prefix and can NEVER be zero page
	if intLit, ok := operand.(*IntegerLiteral); ok {
		// Check if the original token literal starts with # (immediate addressing)
		if strings.HasPrefix(intLit.Token.Literal, "#") {
			// This is immediate addressing like "lda #$01" - zero page optimization is meaningless!
			return
		}
	}

	// Only check instructions that mnemonic.json gives a zero page mode
	if !supportsZeroPage(mnemonic) {
		return
	}

	// At this point we know:
	// 1. operand is not nil
	// 2. operand is NOT immediate addressing (no # prefix in original token)
	// 3. instruction supports zero page addressing

	// Only a literal can be written in a longer form than needed. A symbol
	// whose address is in the zero page already assembles as zero page; there
	// is nothing to suggest.
	intLit, ok := operand.(*IntegerLiteral)
	if !ok {
		return
	}

	// Check if operand is an absolute address that could be zero page
	if addr, ok := a.evaluateExpression(operand); ok && addr >= 0x00 && addr <= 0xFF {
		// This should only apply to direct memory access like "lda $0080"
		// We already verified it's not immediate addressing above

		// ADDITIONAL CHECK: Don't suggest zero-page if it's already zero-page addressing
		// Check if the original token literal is already in zero-page format
		tokenLiteral := strings.ToUpper(intLit.Token.Literal)
		// If token is $XX (2 hex digits), it's already zero-page - don't suggest
		// If token is $00XX or $XXXX (4+ hex digits), it could be optimized to zero-page
		if strings.HasPrefix(tokenLiteral, "$") {
			hexPart := strings.TrimPrefix(tokenLiteral, "$")
			// If it's exactly 2 hex digits, it's already zero-page addressing
			if len(hexPart) == 2 {
				return // Already zero-page addressing - no optimization needed
			}
		}

		a.addHint(token, "Consider zero-page addressing for $%02X (saves 1 byte, 1 cycle)", addr)
	}
}

// checkStyleViolations checks for assembly style guide violations
func (a *SemanticAnalyzer) checkStyleViolations(symbol *Symbol, token Token) {
	config := GetLSPConfig()

	// Check if style guide enforcement is enabled
	if !config.StyleGuideEnforcement.Enabled || !config.StyleGuideEnforcement.ShowHints {
		return
	}
	// Check constant naming (should be UPPER_CASE)
	if symbol.Kind == Constant && config.StyleGuideEnforcement.UpperCaseConstants {
		if !isUpperCase(symbol.Name) {
			a.addHint(token, "Consider UPPER_CASE naming for constant '%s'", symbol.Name)
		}
	}

	// Check label naming (should be descriptive)
	if symbol.Kind == Label && config.StyleGuideEnforcement.DescriptiveLabels && len(symbol.Name) < 3 {
		a.addHint(token, "Consider more descriptive name for label '%s'", symbol.Name)
	}
}

// checkMagicNumbers identifies potential magic numbers
func (a *SemanticAnalyzer) checkMagicNumbers(expr Expression, token Token) {
	config := GetLSPConfig()

	// Check if magic number detection is enabled
	if !config.MagicNumberDetection.Enabled || !config.MagicNumberDetection.ShowHints {
		return
	}
	if literal, ok := expr.(*IntegerLiteral); ok {
		if literal.Value > 255 && literal.Value < 65536 {
			// An address c64memory.json names should be a constant
			if region := exactMemoryRegion(literal.Value); region != nil {
				a.addHint(token, "Consider defining constant for %s ($%04X)", region.Name, literal.Value)
			} else if literal.Value > 0x8000 {
				// High memory addresses should probably be constants
				a.addHint(token, "Consider defining constant for address $%04X", literal.Value)
			}
		}
	}
}

// Helper functions

// isUpperCase checks if a string is in UPPER_CASE format
func isUpperCase(s string) bool {
	for _, r := range s {
		if r >= 'a' && r <= 'z' {
			return false
		}
	}
	return true
}

// 6502 Hardware Bug Detection

// check6502HardwareBugs detects famous 6502 hardware bugs
func (a *SemanticAnalyzer) check6502HardwareBugs(mnemonic string, operand Expression, token Token) {
	config := GetLSPConfig()

	// Check if hardware bug detection is enabled
	if !config.HardwareBugDetection.Enabled || !config.HardwareBugDetection.ShowWarnings {
		return
	}
	switch mnemonic {
	case "JMP":
		// Check for JMP ($xxFF) page boundary bug
		a.checkJMPIndirectBug(operand, token)
	}
}

// checkJMPIndirectBug detects the famous 6502 JMP ($xxFF) page boundary bug
func (a *SemanticAnalyzer) checkJMPIndirectBug(operand Expression, token Token) {
	if operand == nil {
		return
	}

	// Check for indirect addressing: JMP ($xxxx)
	// Only real indirect addressing is affected. The parser keeps the
	// parentheses, so an absolute "jmp $10ff" is an IntegerLiteral and must
	// not be reported here.
	group, ok := operand.(*GroupedExpression)
	if !ok {
		return
	}
	addr, evaluated := a.evaluateExpression(group.Expression)

	// Check if we have a valid address and it triggers the page boundary bug
	if evaluated && (addr&0xFF) == 0xFF {
		a.addWarning(token,
			"JMP ($%04X) triggers 6502 page-boundary bug - "+
				"will read from $%04X and $%04X instead of $%04X/$%04X",
			addr, addr, addr&0xFF00, addr, addr+1)
	}
}

// checkMemoryAccess analyzes memory access patterns for instructions
func (a *SemanticAnalyzer) checkMemoryAccess(mnemonic string, operand Expression, token Token) {
	config := GetLSPConfig()

	// Check if memory layout analysis is enabled
	if !config.MemoryLayoutAnalysis.Enabled {
		return
	}
	// Skip immediate addressing (already checked in checkZeroPageOptimization)
	if intLit, ok := operand.(*IntegerLiteral); ok {
		if strings.HasPrefix(intLit.Token.Literal, "#") {
			return // Immediate addressing - no memory access
		}
	}

	// Get the memory address being accessed
	addr, ok := a.evaluateExpression(operand)
	if !ok {
		return // Cannot evaluate address
	}

	// Determine if this is a write operation based on the mnemonic
	isWrite := a.isWriteInstruction(mnemonic)

	// Analyze the memory access
	a.analyzeMemoryAccess(addr, isWrite, token)
}

// supportsZeroPage reports whether mnemonic.json lists a zero page addressing
// mode for the instruction. The mnemonic is expected in upper case.
func supportsZeroPage(mnemonic string) bool {
	info := mnemonicInfo(mnemonic)
	if info == nil {
		return false
	}
	for _, mode := range info.AddressingModes {
		// Covers "Zeropage", "Zeropage,X" and "Zeropage,Y".
		if strings.HasPrefix(mode.Mode, "Zeropage") {
			return true
		}
	}
	return false
}

// isWriteInstruction determines if an instruction writes to memory, as recorded
// by writes_memory in mnemonic.json.
func (a *SemanticAnalyzer) isWriteInstruction(mnemonic string) bool {
	info := mnemonicInfo(mnemonic)
	return info != nil && info.WritesMemory
}

// mnemonicInfo looks an upper case mnemonic up in the loaded Source of Truth.
func mnemonicInfo(mnemonic string) *EnhancedMnemonicInfo {
	ctx := GetProcessorContext()
	if ctx == nil {
		return nil
	}
	return ctx.AllMnemonics[mnemonic]
}

// Memory access pattern analysis
func (a *SemanticAnalyzer) analyzeMemoryAccess(addr int64, isWrite bool, token Token) {
	config := GetLSPConfig()

	if isWrite && a.context.MemoryMap.IsROMArea(addr) && config.MemoryLayoutAnalysis.ShowROMWriteWarnings {
		a.addWarning(token, "Writing to ROM area $%04X - this will have no effect", addr)
	}

	if a.context.MemoryMap.IsIOArea(addr) && config.MemoryLayoutAnalysis.ShowIOAccess {
		displayAddr := fmt.Sprintf("$%04X", addr)
		if region := exactMemoryRegion(addr); region != nil {
			a.addInfo(token, "%s (%s): %s", displayAddr, region.Name, region.Description)
		} else {
			a.addInfo(token, "I/O register access: %s", displayAddr)
		}
	}

	// Check for stack area usage
	if a.context.MemoryMap.IsStackArea(addr) && config.MemoryLayoutAnalysis.ShowStackWarnings {
		if isWrite {
			a.addWarning(token, "Writing to stack area $%04X - may corrupt stack", addr)
		} else {
			a.addInfo(token, "Reading from stack area $%04X", addr)
		}
	}
}

// Dead Code Detection

// pass4DeadCodeDetection analyzes control flow to find unreachable code
func (a *SemanticAnalyzer) pass4DeadCodeDetection(statements []Statement) {
	config := GetLSPConfig()

	// Check if dead code detection is enabled
	if !config.DeadCodeDetection.Enabled || !config.DeadCodeDetection.ShowWarnings {
		return
	}
	// Use a map to track visited statements to avoid duplicates
	visited := make(map[Statement]bool)
	a.analyzeControlFlowWithVisited(statements, visited)
}

// flattenBlocks puts the statements of plain blocks in line. A block is only a
// scope for names, the program runs straight through it.
func flattenBlocks(statements []Statement) []Statement {
	var flat []Statement
	for _, statement := range statements {
		if block, ok := statement.(*BlockStatement); ok {
			flat = append(flat, flattenBlocks(block.Statements)...)
		} else {
			flat = append(flat, statement)
		}
	}
	return flat
}

// analyzeControlFlowWithVisited detects unreachable code with duplicate prevention
func (a *SemanticAnalyzer) analyzeControlFlowWithVisited(statements []Statement, visited map[Statement]bool) {
	if statements == nil {
		return
	}
	statements = flattenBlocks(statements)

	for i, stmt := range statements {
		if stmt == nil {
			continue
		}

		// Skip if already visited to prevent duplicates
		if visited[stmt] {
			continue
		}
		visited[stmt] = true

		switch statement := stmt.(type) {
		case *InstructionStatement:
			if statement != nil && a.isUnconditionalJump(statement) {
				// Check if there are non-label statements after this jump
				a.checkForDeadCodeAfterJumpWithVisited(statements, i+1, visited)
			}
		case *DirectiveStatement:
			if statement != nil && statement.Block != nil && statement.Block.Statements != nil {
				a.analyzeControlFlowWithVisited(statement.Block.Statements, visited)
			}
		}
	}
}

// isUnconditionalJump checks if an instruction is an unconditional jump
// Uses ProcessorContext to check mnemonic type from mnemonic.json
func (a *SemanticAnalyzer) isUnconditionalJump(stmt *InstructionStatement) bool {
	if stmt == nil || stmt.Token.Literal == "" {
		return false
	}

	mnemonic := strings.ToUpper(stmt.Token.Literal)

	if ctx := GetProcessorContext(); ctx != nil {
		mnemonicInfo := ctx.GetMnemonicInfo(mnemonic)
		if mnemonicInfo != nil {
			// Only JMP (not JSR!) and RTS/RTI are unconditional
			// JSR is categorized as "Jump" but it's a subroutine call that returns
			if mnemonicInfo.Type == "Jump" && mnemonic != "JSR" {
				return true
			}
			// RTS/RTI are Returns (also unconditional)
			if mnemonicInfo.Type == "Return" {
				return true
			}
		}
	}
	return false
}

// checkForDeadCodeAfterJumpWithVisited looks for unreachable code with duplicate prevention
func (a *SemanticAnalyzer) checkForDeadCodeAfterJumpWithVisited(statements []Statement, startIndex int, visited map[Statement]bool) {
	if statements == nil || startIndex >= len(statements) {
		return
	}

	for i := startIndex; i < len(statements); i++ {
		stmt := statements[i]
		if stmt == nil {
			continue
		}

		// Skip if already visited to prevent duplicates
		if visited[stmt] {
			continue
		}
		visited[stmt] = true

		switch statement := stmt.(type) {
		case *LabelStatement:
			// Labels are entry points, so code after them is reachable
			return
		case *InstructionStatement:
			// Found unreachable instruction
			if statement != nil && statement.Token.Literal != "" {
				a.addWarning(statement.Token, "Unreachable code after unconditional jump")
			}
			// Continue checking for more dead code
		case *DirectiveStatement:
			// Check if this is a PC directive (*= or .pc) - these start new code sections
			if statement != nil && statement.Token.Literal != "" {
				tokenLiteral := strings.ToLower(statement.Token.Literal)
				switch tokenLiteral {
				case "*=", ".pc", ".segment":
					// PC directive starts a new code section - code after it is reachable
					return
				case "#if", "#elif", "#else", "#endif":
					// The jump and the code may be in different branches
					return
				case "else":
					continue // reported with its .if
				}
			}
			// Most directives in dead code are also unreachable
			if statement != nil && statement.Name != nil && statement.Token.Literal != "" {
				directive := strings.ToLower(statement.Name.Value)
				// Skip directives that are always valid regardless of control flow
				if !a.isAlwaysReachableDirective(directive) {
					a.addWarning(statement.Token, "Unreachable directive after unconditional jump")
				}
			}
		}
	}
}

// isAlwaysReachableDirective returns true for directives that define symbols or data
// and are always valid regardless of control flow position.
func (a *SemanticAnalyzer) isAlwaysReachableDirective(directive string) bool {
	ctx := GetProcessorContext()
	if ctx == nil {
		return false
	}
	info := ctx.GetDirectiveInfo(directive)
	if info == nil {
		// Not a directive kickass.json knows about, so nothing can be said
		// about it. Leave the warning in place; a typo should stay visible.
		return false
	}
	return !info.FlowDependent
}

// Additional dead code patterns

// processDataDirective handles .byte and .word directives with potential multiple values
func (a *SemanticAnalyzer) processDataDirective(node *DirectiveStatement) {
	if node == nil || a.context == nil {
		return
	}

	directive := strings.ToLower(node.Token.Literal)
	log.Debug("processDataDirective: processing %s", directive)

	// For .byte and .word, we need to validate all values in the list
	// Since the parser might give us different Expression types, we'll need to handle them

	if node.Value != nil {
		log.Debug("processDataDirective: node.Value type=%T, value=%+v", node.Value, node.Value)

		switch directive {
		case ".byte":
			a.validateDataValues(node.Value, "byte", 0, 255, node.Token)
		case ".word":
			a.validateDataValues(node.Value, "word", 0, 65535, node.Token)
		}
	}

	// Update PC for size estimation (but not inside templates)
	if !a.inMacroOrFunction {
		switch directive {
		case ".byte":
			a.context.CurrentPC += dataValueCount(node.Value)
		case ".word":
			a.context.CurrentPC += 2 * dataValueCount(node.Value)
		}
	}
}

// validateDataValues validates single or multiple values in data directives
func (a *SemanticAnalyzer) validateDataValues(expr Expression, dataType string, minVal, maxVal int64, token Token) {
	if expr == nil {
		return
	}

	// Try to evaluate as single expression first
	value, ok := a.evaluateExpression(expr)
	if ok {
		if value < minVal || value > maxVal {
			log.Debug("validateDataValues: ADDING WARNING for value %d out of range", value)
			a.addWarning(token, "Value $%X out of %s range ($%X-$%X)", value, dataType, minVal, maxVal)
		}
	} else {
		log.Debug("validateDataValues: Could not evaluate expression as single value, type=%T", expr)
		// TODO: Handle array/list expressions when we understand the AST better
	}
}

// checkDataValues warns about every number in the list of a data directive that
// fits neither the signed nor the unsigned range.
func (a *SemanticAnalyzer) checkDataValues(list Expression, dataType string, minVal, maxVal int64) {
	array, ok := list.(*ArrayExpression)
	if !ok {
		return
	}
	for _, element := range array.Elements {
		value, token, ok := literalNumber(element)
		if ok && (value < minVal || value > maxVal) {
			a.addWarning(token, "Value %d out of %s range (%d to +%d or 0 to %d)", value, dataType, minVal, -minVal-1, maxVal)
		}
	}
}

// literalNumber returns the value of a plain or negated number and the token it
// starts with.
func literalNumber(expr Expression) (int64, Token, bool) {
	switch node := expr.(type) {
	case *IntegerLiteral:
		return node.Value, node.Token, true
	case *PrefixExpression:
		if number, ok := node.Right.(*IntegerLiteral); ok && node.Operator == "-" {
			return -number.Value, node.Token, true
		}
	}
	return 0, Token{}, false
}

// processIfDirective handles .if conditional compilation directives with dead code detection
func (a *SemanticAnalyzer) processIfDirective(node *DirectiveStatement) {
	if node == nil || node.Value == nil {
		log.Debug("processIfDirective: node or value is nil")
		return
	}

	log.Debug("processIfDirective: evaluating .if condition")

	// Evaluate the condition expression
	conditionValue, evaluated := a.evaluateExpression(node.Value)
	log.Debug("processIfDirective: condition value=%d, evaluated=%v", conditionValue, evaluated)

	// Check for dead code: .if (0) or .if (false)
	if evaluated && conditionValue == 0 {
		log.Debug("processIfDirective: detected dead code block (.if condition is false)")
		a.addDeadCodeWarningsForIfBlock(node)
	}

	// For other condition values, we could add additional analysis
	// For example, .if (1) is always true, .if (variable) depends on runtime
}

// addDeadCodeWarningsForIfBlock adds warnings for statements inside a dead .if block
func (a *SemanticAnalyzer) addDeadCodeWarningsForIfBlock(node *DirectiveStatement) {
	if node == nil || node.Block == nil || node.Block.Statements == nil {
		log.Debug("addDeadCodeWarningsForIfBlock: no block or statements")
		return
	}

	log.Debug("addDeadCodeWarningsForIfBlock: processing %d statements in dead block", len(node.Block.Statements))

	// Warn about each statement in the dead code block
	for _, stmt := range flattenBlocks(node.Block.Statements) {
		if stmt == nil {
			continue
		}

		switch statement := stmt.(type) {
		case *InstructionStatement:
			if statement != nil && statement.Token.Literal != "" {
				log.Debug("addDeadCodeWarningsForIfBlock: adding warning for instruction %s", statement.Token.Literal)
				a.addWarning(statement.Token, "Dead code: instruction '%s' will never be executed (.if condition is always false)", statement.Token.Literal)
			}
		case *DirectiveStatement:
			if statement != nil && statement.Token.Literal != "" {
				log.Debug("addDeadCodeWarningsForIfBlock: adding warning for directive %s", statement.Token.Literal)
				a.addWarning(statement.Token, "Dead code: directive '%s' will never be executed (.if condition is always false)", statement.Token.Literal)
			}
		case *LabelStatement:
			if statement != nil && statement.Name != nil {
				log.Debug("addDeadCodeWarningsForIfBlock: adding warning for label %s", statement.Name.Value)
				a.addWarning(statement.Token, "Dead code: label '%s' is in unreachable block (.if condition is always false)", statement.Name.Value)
			}
		default:
			// For other statement types, add a generic warning
			log.Debug("addDeadCodeWarningsForIfBlock: adding generic warning for statement type %T", statement)
			// Create a generic token for the warning
			token := Token{
				Type:    TOKEN_COMMENT, // Generic type for unidentified statements
				Literal: "unknown",
				Line:    1, // We'll use a default position
				Column:  1,
			}
			a.addWarning(token, "Dead code: statement will never be executed (.if condition is always false)")
		}
	}
}

// blockHasReturnStatement checks if a block contains a .return directive
func (a *SemanticAnalyzer) blockHasReturnStatement(block *BlockStatement) bool {
	if block == nil {
		return false
	}

	for _, stmt := range block.Statements {
		// Check if this statement is a .return directive
		if directiveStmt, ok := stmt.(*DirectiveStatement); ok {
			if strings.ToLower(directiveStmt.Token.Literal) == ".return" {
				return true
			}
			// Recursively check nested blocks (e.g., .if statements)
			if directiveStmt.Block != nil {
				if a.blockHasReturnStatement(directiveStmt.Block) {
					return true
				}
			}
		}
		// Check if this is a block statement with nested statements
		if blockStmt, ok := stmt.(*BlockStatement); ok {
			if a.blockHasReturnStatement(blockStmt) {
				return true
			}
		}
	}

	return false
}
