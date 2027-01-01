package lsp

import (
	"fmt"
	"strconv"
	"strings"

	log "c64.nvim/internal/log"
)

// Operator precedence constants. The manual says expressions "obey the standard
// precedence rules" (4.4) without giving a table; Kick Assembler's value and
// math semantics are built on Java, so the Java ordering is used here.
const (
	_ int = iota
	LOWEST
	TERNARY     // ?:
	LOGICAL_OR  // ||
	LOGICAL_AND // &&
	BIT_OR      // |
	BIT_XOR     // ^
	BIT_AND     // &
	EQUALS      // == !=
	LESSGREATER // < > <= >=
	SHIFT       // << >>
	SUM         // + -
	PRODUCT     // * /
	PREFIX      // -x ~x !x <x >x
	CALL        // myFunction(x)
	MEMBER      // object.member
)

// precedences maps token types to their infix precedence. A token missing here
// terminates the expression, which is how statement boundaries are found.
var precedences = map[TokenType]int{
	TOKEN_QUESTION:      TERNARY,
	TOKEN_LOGICAL_OR:    LOGICAL_OR,
	TOKEN_LOGICAL_AND:   LOGICAL_AND,
	TOKEN_BITWISE_OR:    BIT_OR,
	TOKEN_BITWISE_XOR:   BIT_XOR,
	TOKEN_BITWISE_AND:   BIT_AND,
	TOKEN_EQUAL_EQUAL:   EQUALS,
	TOKEN_NOT_EQUAL:     EQUALS,
	TOKEN_EQUAL:         EQUALS, // assignment, kept for enum members
	TOKEN_LESS:          LESSGREATER,
	TOKEN_GREATER:       LESSGREATER,
	TOKEN_LESS_EQUAL:    LESSGREATER,
	TOKEN_GREATER_EQUAL: LESSGREATER,
	TOKEN_LEFT_SHIFT:    SHIFT,
	TOKEN_RIGHT_SHIFT:   SHIFT,
	TOKEN_PLUS:          SUM,
	TOKEN_MINUS:         SUM,
	TOKEN_SLASH:         PRODUCT,
	TOKEN_ASTERISK:      PRODUCT,
	TOKEN_LPAREN:        CALL,
	TOKEN_DOT:           MEMBER,
}

// Context-Aware Parser for 6510/C64/Kick Assembler
// Uses ContextAwareLexer and produces Enhanced AST

// ContextAwareParser represents the new context-aware parser
type ContextAwareParser struct {
	lexer        *ContextAwareLexer
	uri          string // every diagnostic from one parse belongs to this file
	currentToken *ContextToken
	peekToken    *ContextToken
	typeChecks   map[string]bool // names used with .getType() in a pseudocommand
	diagnostics  []Diagnostic
	processorCtx *ProcessorContext
	debugMode    bool
}

// NewContextAwareParser creates a new context-aware parser instance
func NewContextAwareParser(lexer *ContextAwareLexer, processorCtx *ProcessorContext) *ContextAwareParser {
	p := &ContextAwareParser{
		lexer:        lexer,
		uri:          lexer.uri,
		diagnostics:  []Diagnostic{},
		processorCtx: processorCtx,
		debugMode:    IsParserDebugModeEnabled(),
	}

	// Read first two tokens
	p.nextToken()
	p.nextToken()

	return p
}

// tokenFrom converts a lexer token into the AST token type, carrying the
// originating file along so that diagnostics can be routed back to it once
// several files have been spliced into one translation unit.
func tokenFrom(ct *ContextToken) Token {
	return Token{
		Type:    ct.Type,
		Literal: ct.Literal,
		Line:    ct.Line,
		Column:  ct.Column,
		File:    ct.File,
	}
}

// nextToken advances the parser to the next token
func (p *ContextAwareParser) nextToken() {
	p.currentToken = p.peekToken
	p.peekToken = p.lexer.NextToken()

	if p.currentToken != nil && p.typeChecks != nil {
		if name, isCheck := strings.CutSuffix(p.currentToken.Literal, ".getType"); isCheck {
			p.typeChecks[name] = true
		}
	}

	if p.debugMode && p.currentToken != nil {
		log.Debug("Parser: Token %s '%s' at Line %d, Col %d (State: %s)",
			p.currentToken.Type.String(),
			p.currentToken.Literal,
			p.currentToken.Line,
			p.currentToken.Column,
			p.currentToken.Context.State.String())
	}
}

// ParseProgram is the entry point for parsing
func (p *ContextAwareParser) ParseProgram() *Program {
	program := &Program{
		Statements: []Statement{},
	}

	if p.debugMode {
		log.Debug("ContextAwareParser: Starting program parsing")
	}

	for p.currentToken.Type != TOKEN_EOF {
		if p.currentToken == nil {
			break
		}

		stmt := p.parseStatement()
		if stmt != nil {
			program.Statements = append(program.Statements, stmt)
		}

		p.nextToken()
	}

	if p.debugMode {
		log.Debug("ContextAwareParser: Parsed %d statements", len(program.Statements))
	}

	return program
}

// parseStatement parses a single statement based on current token type and context
func (p *ContextAwareParser) parseStatement() Statement {
	if p.currentToken == nil {
		return nil
	}

	// Skip comments
	if p.currentToken.Type == TOKEN_COMMENT {
		return nil
	}

	switch p.currentToken.Type {
	case TOKEN_LABEL:
		return p.parseLabelStatement()
	case TOKEN_MULTILABEL:
		return p.parseMultiLabelStatement()

	case TOKEN_MNEMONIC_STD, TOKEN_MNEMONIC_CTRL, TOKEN_MNEMONIC_ILL:
		return p.parseInstructionStatement()

	case TOKEN_DIRECTIVE_PC:
		return p.parseProgramCounterDirective()

	case TOKEN_DIRECTIVE_KICK_PRE, TOKEN_DIRECTIVE_KICK_FLOW,
		TOKEN_DIRECTIVE_KICK_ASM, TOKEN_DIRECTIVE_KICK_DATA, TOKEN_DIRECTIVE_KICK_TEXT:
		return p.parseDirectiveStatement()

	case TOKEN_LBRACE:
		return p.parseBlockStatement()

	case TOKEN_ELSE:
		return p.parseElse()

	case TOKEN_AT:
		// "@name:" defines a label in the root scope
		if p.peekToken.Type == TOKEN_LABEL {
			p.nextToken()
			stmt := p.parseLabelStatement()
			stmt.Root = true
			return stmt
		}
		return nil

	case TOKEN_IDENTIFIER:
		// A '(' right behind the name calls a macro. With a blank in between it
		// belongs to the argument of a pseudocommand, as in "mov ($10),y : $20".
		if p.peekToken.Type == TOKEN_LPAREN && p.peekToken.Line == p.currentToken.Line &&
			p.peekToken.Column == p.currentToken.Column+len(p.currentToken.Literal) {
			return p.parseMacroOrFunctionCallStatement()
		}
		// Everything else is the call of a pseudocommand, like "mov #$05 : $80".
		// Whether it exists is only known once all symbols are collected.
		return p.parsePseudocommandCallStatement()
	default:
		// Unknown statement
		if p.debugMode {
			log.Debug("ContextAwareParser: Unknown statement type %s at Line %d",
				p.currentToken.Type.String(), p.currentToken.Line)
		}
		return nil
	}
}

// parseLabelStatement parses a label definition
func (p *ContextAwareParser) parseLabelStatement() *LabelStatement {
	stmt := &LabelStatement{
		Token: tokenFrom(p.currentToken),
	}

	// Extract label name (remove trailing ':')
	labelName := strings.TrimSuffix(p.currentToken.Literal, ":")

	stmt.Name = &Identifier{
		Token: stmt.Token,
		Value: labelName,
	}

	if p.debugMode {
		log.Debug("ContextAwareParser: Parsed label '%s' at Line %d", labelName, stmt.Token.Line)
	}

	return stmt
}

// parseMultiLabelStatement parses a multi-label definition (!label:)
func (p *ContextAwareParser) parseMultiLabelStatement() *LabelStatement {
	stmt := &LabelStatement{
		Token: tokenFrom(p.currentToken),
	}

	// Extract multi-label name (remove leading '!' and trailing ':')
	// e.g., "!loop:" -> "loop"
	labelName := strings.TrimPrefix(p.currentToken.Literal, "!")
	labelName = strings.TrimSuffix(labelName, ":")

	stmt.Name = &Identifier{
		Token: stmt.Token,
		Value: labelName,
	}

	if p.debugMode {
		log.Debug("ContextAwareParser: Parsed multi-label '!%s:' at Line %d", labelName, stmt.Token.Line)
	}

	return stmt
}

// parseInstructionStatement parses a 6510 instruction with addressing mode
func (p *ContextAwareParser) parseInstructionStatement() *InstructionStatement {
	stmt := &InstructionStatement{
		Token: tokenFrom(p.currentToken),
	}

	// Store mnemonic info in token literal (for now, until we have enhanced AST)
	// The mnemonic is already in Token.Literal

	// An extension like in "lda.abs $10" forces the addressing mode
	if p.peekToken.Type == TOKEN_DOT && p.peekToken.Line == stmt.Token.Line {
		p.nextToken()
		p.nextToken()
		stmt.Extension = strings.ToLower(p.currentToken.Literal)
	}

	// Check if there's an operand by peeking at next token
	// Don't advance if next token is EOF or statement terminator
	if p.peekToken.Type != TOKEN_EOF && !p.isNextTokenStatementTerminator() {
		// Parse operand if present
		p.nextToken()
		stmt.Operand = p.parseOperand()
	}

	// TODO: Validate addressing mode using metadata from ContextToken
	// For now, we use the existing InstructionStatement structure

	if p.debugMode {
		log.Debug("ContextAwareParser: Parsed instruction '%s' at Line %d", stmt.Token.Literal, stmt.Token.Line)
	}

	return stmt
}

// parseOperand parses the operand of an instruction or the argument of a
// pseudocommand: an expression with an optional index register behind it.
func (p *ContextAwareParser) parseOperand() Expression {
	operand := p.parseExpression(LOWEST)
	if p.peekToken.Type != TOKEN_COMMA {
		return operand
	}
	p.nextToken() // move to comma
	if p.peekToken.Type != TOKEN_IDENTIFIER {
		return operand
	}
	indexReg := strings.ToUpper(p.peekToken.Literal)
	if indexReg != "X" && indexReg != "Y" {
		return operand
	}
	p.nextToken() // move to X or Y

	register := tokenFrom(p.currentToken)
	register.Literal = indexReg
	comma := register
	comma.Type, comma.Literal = TOKEN_COMMA, ","
	return &InfixExpression{
		Token:    comma,
		Left:     operand,
		Operator: ",",
		Right:    &Identifier{Token: register, Value: indexReg},
	}
}

// parseProgramCounterDirective parses *= and .pc = directives
func (p *ContextAwareParser) parseProgramCounterDirective() *DirectiveStatement {
	directiveLiteral := p.currentToken.Literal
	if strings.HasPrefix(directiveLiteral, "*") {
		directiveLiteral = "*=" // the source may have blanks in between
	}

	stmt := &DirectiveStatement{
		Token: Token{
			Type:    p.currentToken.Type,
			Literal: directiveLiteral,
			Line:    p.currentToken.Line,
			Column:  p.currentToken.Column,
		},
		Name: &Identifier{
			Token: Token{
				Type:    p.currentToken.Type,
				Literal: directiveLiteral,
				Line:    p.currentToken.Line,
				Column:  p.currentToken.Column,
			},
			Value: directiveLiteral,
		},
	}

	// Move to next token
	p.nextToken()

	// For .pc, expect '=' token
	if directiveLiteral == ".pc" {
		if p.currentToken.Type == TOKEN_EQUAL {
			p.nextToken() // skip '='
		} else {
			p.addError("Expected '=' after .pc directive", p.currentToken.Line, p.currentToken.Column)
		}
	}

	// Parse address expression
	if p.currentToken.Type != TOKEN_EOF && !p.isStatementTerminator() {
		stmt.Value = p.parseExpression(LOWEST)

		// The name of the memory block and "virtual" may follow
		if p.peekToken.Type == TOKEN_STRING && p.peekToken.Line == p.currentToken.Line {
			p.nextToken()
		}
		if p.peekToken.Literal == "virtual" && p.peekToken.Line == p.currentToken.Line {
			p.nextToken()
		}
	}

	if p.debugMode {
		log.Debug("ContextAwareParser: Parsed program counter directive '%s' at Line %d", directiveLiteral, stmt.Token.Line)
	}

	return stmt
}

// parseDirectiveStatement parses a Kick Assembler directive
func (p *ContextAwareParser) parseDirectiveStatement() *DirectiveStatement {
	directiveName := strings.ToLower(p.currentToken.Literal)

	// Check SourceType from kickass.json to determine parsing strategy
	var sourceType StatementSourceType = SourceUnknown
	if p.processorCtx != nil {
		// Check preprocessor statements first
		if info, found := p.processorCtx.PreprocessorStatements[directiveName]; found {
			sourceType = info.SourceType
		} else if info, found := p.processorCtx.Directives[directiveName]; found {
			sourceType = info.SourceType
		}
	}

	// Route to appropriate parser based on SourceType
	if sourceType == SourcePreprocessor {
		return p.parseDefineDirective()
	}

	// Special handling for specific directive types (v0.9.7)
	switch directiveName {
	case ".pc":
		return p.parseProgramCounterDirective()
	case ".encoding":
		return p.parseEncodingDirective()
	case ".import":
		return p.parseImportDirective()
	case ".function":
		return p.parseFunctionDirective()
	case ".macro":
		return p.parseMacroDirective()
	case ".pseudocommand":
		return p.parsePseudocommandDirective()
	case ".namespace":
		return p.parseNamespaceDirective()
	case ".enum":
		return p.parseEnumDirective()
	case ".struct":
		return p.parseStructDirective()
	}

	// Special handling for data directives with comma-separated values
	if isDataDirective(directiveName) {
		return p.parseDataDirective()
	}

	// Special handling for .for loops
	if directiveName == ".for" {
		return p.parseForDirective()
	}

	// Special handling for .if and .while
	if p.processorCtx != nil {
		if info := p.processorCtx.GetDirectiveInfo(directiveName); info != nil && info.ControlsStatement {
			return p.parseConditionalDirective()
		}
	}

	// Special handling for named directives (.const, .var, .label)
	if isNamedDirective(directiveName) {
		return p.parseNamedDirective()
	}

	// Generic directive parsing - check if directive is valid
	// Validate directive exists in kickass.json (via processorCtx)
	isValidDirective := false
	if p.processorCtx != nil {
		directiveInfo := p.processorCtx.GetDirectiveInfo(directiveName)
		isValidDirective = (directiveInfo != nil)
	}

	// If directive is not valid, generate error
	if !isValidDirective {
		p.addError(fmt.Sprintf("Unknown directive '%s'", directiveName), p.currentToken.Line, p.currentToken.Column)
	}

	stmt := &DirectiveStatement{
		Token: tokenFrom(p.currentToken),
		Name: &Identifier{
			Token: Token{
				Type:    p.currentToken.Type,
				Literal: directiveName,
				Line:    p.currentToken.Line,
				Column:  p.currentToken.Column,
			},
			Value: directiveName,
		},
	}

	// A block without a value in front of it, e.g. .zp { ... }
	if p.peekToken.Type == TOKEN_LBRACE {
		return stmt
	}

	// Parse directive value/expression
	p.nextToken()
	if p.currentToken.Type != TOKEN_EOF && !p.isStatementTerminator() {
		hasParameters := p.currentToken.Type == TOKEN_LBRACKET
		stmt.Value = p.parseExpression(LOWEST)

		// More values: .assert "x", a, b and .segment Code [start=$1000] "Name"
		values := &ArrayExpression{Token: stmt.Token, Elements: []Expression{stmt.Value}}
		for p.peekToken.Line == p.currentToken.Line {
			if p.peekToken.Type == TOKEN_COMMA {
				p.nextToken() // move to comma
			} else if p.peekToken.Type != TOKEN_LBRACKET && p.peekToken.Type != TOKEN_STRING {
				break
			}
			p.nextToken()
			if p.currentToken.Type == TOKEN_LBRACE {
				p.parseBlockStatement() // code to compare: .assert "x", { nop }, { nop }
				continue
			}
			values.Elements = append(values.Elements, p.parseExpression(LOWEST))
		}
		if len(values.Elements) > 1 {
			stmt.Value = values
		}

		// A list of parameters in front of a block of such lists: .disk [...] { [...], [...] }
		if hasParameters && p.peekToken.Type == TOKEN_LBRACE {
			p.nextToken()
			for p.peekToken.Type == TOKEN_LBRACKET || p.peekToken.Type == TOKEN_COMMA ||
				p.peekToken.Type == TOKEN_COMMENT || p.peekToken.Type == TOKEN_COMMENT_BLOCK {
				p.nextToken()
				if p.currentToken.Type == TOKEN_LBRACKET {
					p.parseBracketExpression()
				}
			}
			if p.peekToken.Type == TOKEN_RBRACE {
				p.nextToken()
			}
		}
	}

	if p.debugMode {
		log.Debug("ContextAwareParser: Parsed directive '%s' at Line %d", directiveName, stmt.Token.Line)
	}

	return stmt
}

// parseDataDirective parses data directives (.byte, .word, .text) with comma-separated values
func (p *ContextAwareParser) parseDataDirective() *DirectiveStatement {
	directiveName := strings.ToLower(p.currentToken.Literal)

	stmt := &DirectiveStatement{
		Token: tokenFrom(p.currentToken),
		Name: &Identifier{
			Token: Token{
				Type:    p.currentToken.Type,
				Literal: directiveName,
				Line:    p.currentToken.Line,
				Column:  p.currentToken.Column,
			},
			Value: directiveName,
		},
	}

	// Parse comma-separated values
	values := []Expression{}
	p.nextToken()

	// Parse first value
	if p.currentToken.Type != TOKEN_EOF && !p.isStatementTerminator() {
		firstValue := p.parseExpression(LOWEST)
		if firstValue != nil {
			values = append(values, firstValue)
		}

		// Parse remaining comma-separated values
		for p.peekToken.Type == TOKEN_COMMA {
			p.nextToken() // consume current value
			p.nextToken() // consume comma

			if p.currentToken.Type == TOKEN_EOF || p.isStatementTerminator() {
				break
			}

			value := p.parseExpression(LOWEST)
			if value != nil {
				values = append(values, value)
			}
		}
	}

	// Store values as ArrayExpression
	if len(values) > 0 {
		stmt.Value = &ArrayExpression{
			Token:    stmt.Token,
			Elements: values,
		}
	}

	if p.debugMode {
		log.Debug("ContextAwareParser: Parsed data directive '%s' with %d values at Line %d",
			directiveName, len(values), stmt.Token.Line)
	}

	return stmt
}

// parseNamedDirective parses directives with named identifiers (.const, .var, .label)
// Format: .const constant_name = value
func (p *ContextAwareParser) parseNamedDirective() *DirectiveStatement {
	directiveName := strings.ToLower(p.currentToken.Literal)
	directiveToken := p.currentToken

	stmt := &DirectiveStatement{
		Token: tokenFrom(directiveToken),
	}

	// Next token should be the identifier name (e.g., magic_number, counter)
	p.nextToken()
	stmt.Root = p.acceptRootMarker()

	if p.currentToken.Type == TOKEN_IDENTIFIER {
		// Set the name to the identifier, not the directive
		stmt.Name = &Identifier{
			Token: tokenFrom(p.currentToken),
			Value: p.currentToken.Literal,
		}

		// Check for '=' sign
		if p.peekToken.Type == TOKEN_EQUAL {
			p.nextToken() // consume identifier
			p.nextToken() // consume '='

			// Parse the value expression
			if p.currentToken.Type != TOKEN_EOF && !p.isStatementTerminator() {
				stmt.Value = p.parseExpression(LOWEST)
			}
		}
	} else {
		// No identifier found, use directive name as fallback
		stmt.Name = &Identifier{
			Token: Token{
				Type:    directiveToken.Type,
				Literal: directiveName,
				Line:    directiveToken.Line,
				Column:  directiveToken.Column,
			},
			Value: directiveName,
		}
	}

	if p.debugMode {
		if stmt.Name != nil {
			log.Debug("ContextAwareParser: Parsed named directive '%s' with name '%s' at Line %d",
				directiveName, stmt.Name.Value, stmt.Token.Line)
		}
	}

	return stmt
}

// parseForDirective parses .for loop directive
func (p *ContextAwareParser) parseForDirective() *DirectiveStatement {
	stmt := &DirectiveStatement{
		Token: tokenFrom(p.currentToken),
		Name: &Identifier{
			Token: Token{
				Type:    TOKEN_DIRECTIVE_KICK_FLOW,
				Literal: ".for",
				Line:    p.currentToken.Line,
				Column:  p.currentToken.Column,
			},
			Value: ".for",
		},
	}

	// Parse (var i = 0; i < 3; i++)
	// For now, skip the entire parameter list until we find the closing )
	p.nextToken()
	if p.currentToken.Type == TOKEN_LPAREN {
		parenDepth := 1
		p.nextToken() // skip (

		// Skip all tokens until we find the matching )
		for parenDepth > 0 && p.currentToken.Type != TOKEN_EOF {
			if p.currentToken.Type == TOKEN_LPAREN {
				parenDepth++
			} else if p.currentToken.Type == TOKEN_RPAREN {
				parenDepth--
			}
			if parenDepth > 0 {
				p.nextToken()
			}
		}
		// Now currentToken should be the closing )
	}

	stmt.Block = p.parseControlledStatement()

	if p.debugMode {
		log.Debug("ContextAwareParser: Parsed .for directive at Line %d", stmt.Token.Line)
	}

	return stmt
}

// parseConditionalDirective parses .if and .while
func (p *ContextAwareParser) parseConditionalDirective() *DirectiveStatement {
	token := tokenFrom(p.currentToken)
	stmt := &DirectiveStatement{
		Token: token,
		Name:  &Identifier{Token: token, Value: strings.ToLower(token.Literal)},
	}

	// Parse condition
	p.nextToken()
	if p.currentToken.Type == TOKEN_LPAREN {
		stmt.Value = p.parseExpression(LOWEST)
	}

	stmt.Block = p.parseControlledStatement()

	if p.debugMode {
		log.Debug("ContextAwareParser: Parsed %s directive at Line %d", stmt.Name.Value, stmt.Token.Line)
	}

	return stmt
}

// parseElse parses the else branch behind an .if. It is a statement of its own.
func (p *ContextAwareParser) parseElse() *DirectiveStatement {
	token := tokenFrom(p.currentToken)
	return &DirectiveStatement{
		Token: token,
		Name:  &Identifier{Token: token, Value: token.Literal},
		Block: p.parseControlledStatement(),
	}
}

// parseControlledStatement parses what follows the header of .if, .for and
// .while or an else: a block or a single statement. Both have a scope of their
// own, so the single statement is returned as a block as well.
func (p *ContextAwareParser) parseControlledStatement() *BlockStatement {
	for p.peekToken.Type == TOKEN_COMMENT || p.peekToken.Type == TOKEN_COMMENT_BLOCK {
		p.nextToken()
	}
	if p.peekToken.Type == TOKEN_EOF || p.peekToken.Type == TOKEN_RBRACE {
		return nil
	}
	p.nextToken()
	if p.currentToken.Type == TOKEN_LBRACE {
		return p.parseBlockStatement()
	}

	block := &BlockStatement{Token: tokenFrom(p.currentToken)}
	for {
		stmt := p.parseStatement()
		if stmt != nil {
			block.Statements = append(block.Statements, stmt)
		}
		// Labels belong to the statement behind them
		if _, isLabel := stmt.(*LabelStatement); !isLabel || p.peekToken.Line != p.currentToken.Line ||
			p.peekToken.Type == TOKEN_RBRACE || p.peekToken.Type == TOKEN_EOF {
			break
		}
		p.nextToken()
	}
	block.EndToken = tokenFrom(p.currentToken)
	block.EndToken.Column += len(p.currentToken.Literal)
	return block
}

// parseBlockStatement parses a block { ... }
func (p *ContextAwareParser) parseBlockStatement() *BlockStatement {
	block := &BlockStatement{
		Token:      tokenFrom(p.currentToken),
		Statements: []Statement{},
	}

	p.nextToken() // skip {

	for p.currentToken.Type != TOKEN_RBRACE && p.currentToken.Type != TOKEN_EOF {
		if p.debugMode {
			log.Debug("parseBlockStatement: currentToken=%s (%s) at line %d",
				p.currentToken.Literal, p.currentToken.Type.String(), p.currentToken.Line)
		}

		// Check if we've hit the closing brace before trying to parse
		if p.currentToken.Type == TOKEN_RBRACE {
			if p.debugMode {
				log.Debug("parseBlockStatement: Hit closing brace, breaking")
			}
			break
		}

		stmt := p.parseStatement()
		if stmt != nil {
			block.Statements = append(block.Statements, stmt)
		}
		p.nextToken()
	}

	// Record the token the block ended on. Callers derive the block's range
	// from it; leaving it at the zero value made every namespace scope end at
	// line -1, so no scope ever matched a line lookup.
	block.EndToken = tokenFrom(p.currentToken)

	if p.debugMode {
		log.Debug("parseBlockStatement: Exited loop, currentToken=%s", p.currentToken.Literal)
	}

	return block
}

// parseEnumBlock parses an enum block with special handling for enum member syntax
// Enum members have the format: IDENTIFIER = value [, IDENTIFIER = value]*
func (p *ContextAwareParser) parseEnumBlock() *BlockStatement {
	block := &BlockStatement{
		Token:      tokenFrom(p.currentToken),
		Statements: []Statement{},
	}

	p.nextToken() // skip {

	for p.currentToken.Type != TOKEN_RBRACE && p.currentToken.Type != TOKEN_EOF {
		// Check if we've hit the closing brace
		if p.currentToken.Type == TOKEN_RBRACE {
			break
		}

		// Skip commas between enum members
		if p.currentToken.Type == TOKEN_COMMA {
			p.nextToken()
			continue
		}

		// Skip comments; they are legal between enum members
		if p.currentToken.Type == TOKEN_COMMENT || p.currentToken.Type == TOKEN_COMMENT_BLOCK {
			p.nextToken()
			continue
		}

		// Parse enum member: IDENTIFIER = value
		if p.currentToken.Type == TOKEN_IDENTIFIER {
			// Create a simple assignment statement for the enum member
			memberName := p.currentToken.Literal
			memberToken := p.currentToken

			p.nextToken() // Move past identifier

			// Expect '=' or ',' (if no value is specified, it auto-increments)
			if p.currentToken.Type == TOKEN_EQUAL {
				p.nextToken() // Move past '='

				// Parse the value expression
				value := p.parseExpression(LOWEST)

				// Move past the value to next token (comma or identifier)
				p.nextToken()

				// Create a simple statement to represent the enum member
				// We'll store it as a variable declaration for symbol table purposes
				stmt := &DirectiveStatement{
					Token: Token{
						Type:    TOKEN_DIRECTIVE_KICK_DATA,
						Literal: ".const",
						Line:    memberToken.Line,
						Column:  memberToken.Column,
						File:    memberToken.File,
					},
					Name: &Identifier{
						Token: Token{
							Type:    TOKEN_IDENTIFIER,
							Literal: memberName,
							Line:    memberToken.Line,
							Column:  memberToken.Column,
							File:    memberToken.File,
						},
						Value: memberName,
					},
					Value: value,
				}
				block.Statements = append(block.Statements, stmt)
			} else {
				// No explicit value, enum auto-increments
				// Still add it to symbol table
				stmt := &DirectiveStatement{
					Token: Token{
						Type:    TOKEN_DIRECTIVE_KICK_DATA,
						Literal: ".const",
						Line:    memberToken.Line,
						Column:  memberToken.Column,
						File:    memberToken.File,
					},
					Name: &Identifier{
						Token: Token{
							Type:    TOKEN_IDENTIFIER,
							Literal: memberName,
							Line:    memberToken.Line,
							Column:  memberToken.Column,
							File:    memberToken.File,
						},
						Value: memberName,
					},
				}
				block.Statements = append(block.Statements, stmt)
			}
		} else {
			// Unexpected token in enum block
			p.addError(fmt.Sprintf("Expected enum member identifier, got %s", p.currentToken.Literal), p.currentToken.Line, p.currentToken.Column)
			p.nextToken()
		}
	}

	block.EndToken = tokenFrom(p.currentToken)

	return block
}

// Helper functions

// isDirectiveTokenType reports whether a token starts a directive. Testing the
// token type rather than a "." prefix on the literal also covers preprocessor
// statements, which start with "#": without this an instruction swallows the
// following #endif as its operand and the #if block is reported as unclosed.
func isDirectiveTokenType(t TokenType) bool {
	switch t {
	case TOKEN_DIRECTIVE_PC,
		TOKEN_DIRECTIVE_KICK_PRE,
		TOKEN_DIRECTIVE_KICK_FLOW,
		TOKEN_DIRECTIVE_KICK_ASM,
		TOKEN_DIRECTIVE_KICK_DATA,
		TOKEN_DIRECTIVE_KICK_TEXT:
		return true
	}
	return false
}

// isStatementTerminator checks if current token terminates a statement
func (p *ContextAwareParser) isStatementTerminator() bool {
	return p.currentToken.Type == TOKEN_EOF ||
		p.currentToken.Type == TOKEN_RBRACE ||
		p.currentToken.Type == TOKEN_ELSE ||
		p.currentToken.Type == TOKEN_LABEL ||
		p.currentToken.Type == TOKEN_MULTILABEL ||
		p.currentToken.Type == TOKEN_MNEMONIC_STD ||
		p.currentToken.Type == TOKEN_MNEMONIC_CTRL ||
		p.currentToken.Type == TOKEN_MNEMONIC_ILL ||
		isDirectiveTokenType(p.currentToken.Type)
}

func (p *ContextAwareParser) isNextTokenStatementTerminator() bool {
	return p.peekToken.Type == TOKEN_EOF ||
		p.peekToken.Type == TOKEN_LABEL ||
		p.peekToken.Type == TOKEN_MULTILABEL ||
		p.peekToken.Type == TOKEN_MNEMONIC_STD ||
		p.peekToken.Type == TOKEN_MNEMONIC_CTRL ||
		p.peekToken.Type == TOKEN_MNEMONIC_ILL ||
		p.peekToken.Type == TOKEN_LBRACE ||
		p.peekToken.Type == TOKEN_RBRACE ||
		p.peekToken.Type == TOKEN_ELSE ||
		isDirectiveTokenType(p.peekToken.Type)
}

// isDataDirective checks if a directive is a data directive
func isDataDirective(directive string) bool {
	dataDirectives := []string{".byte", ".word", ".dword", ".text", ".fill", ".align"}
	for _, d := range dataDirectives {
		if directive == d {
			return true
		}
	}
	return false
}

// isNamedDirective checks if a directive requires a name identifier (.const, .var, .label)
func isNamedDirective(directive string) bool {
	namedDirectives := []string{".const", ".var", ".label"}
	for _, d := range namedDirectives {
		if directive == d {
			return true
		}
	}
	return false
}

// validateAddressingMode validates if the addressing mode is valid for the mnemonic
func (p *ContextAwareParser) validateAddressingMode(stmt *InstructionStatement) {
	// TODO: Implement addressing mode validation using MnemonicInfo.AddressingModes
	// This will check if the parsed operand matches one of the valid addressing modes
}

// Errors returns all diagnostics collected during parsing
func (p *ContextAwareParser) Errors() []Diagnostic {
	return p.diagnostics
}

// addError adds a diagnostic error
func (p *ContextAwareParser) addError(message string, line, column int) {
	diagnostic := Diagnostic{
		Severity: SeverityError,
		Range: Range{
			Start: Position{Line: line - 1, Character: column - 1},
			End:   Position{Line: line - 1, Character: column + 10},
		},
		Message: message,
		Source:  "context-aware-parser",
		URI:     p.uri,
	}
	p.diagnostics = append(p.diagnostics, diagnostic)
}

// Expression parsing methods adapted from old parser

// parseExpression parses expressions with operator precedence
func (p *ContextAwareParser) parseExpression(precedence int) Expression {
	if p.currentToken == nil || p.currentToken.Type == TOKEN_COMMENT {
		return nil
	}

	if p.debugMode && p.currentToken.Type == TOKEN_RBRACE {
		log.Debug("parseExpression: Called with RBRACE token at Line %d", p.currentToken.Line)
	}

	// Parse prefix expression
	var leftExp Expression

	switch p.currentToken.Type {
	case TOKEN_IDENTIFIER:
		leftExp = p.parseIdentifier()
	case TOKEN_MULTILABEL_FWD, TOKEN_MULTILABEL_BACK:
		leftExp = p.parseMultiLabelReference()
	case TOKEN_NUMBER_DEC, TOKEN_NUMBER_HEX, TOKEN_NUMBER_BIN:
		leftExp = p.parseIntegerLiteral()
	case TOKEN_STRING:
		leftExp = p.parseStringLiteral()
	case TOKEN_ASTERISK:
		// Program Counter expression
		leftExp = p.parseProgramCounter()
	case TOKEN_HASH, TOKEN_MINUS, TOKEN_PLUS, TOKEN_LESS, TOKEN_GREATER, TOKEN_DOT, TOKEN_AT,
		TOKEN_BITWISE_NOT, TOKEN_LOGICAL_NOT:
		leftExp = p.parsePrefixExpression()
	case TOKEN_LPAREN:
		leftExp = p.parseGroupedExpression()
	case TOKEN_LBRACKET:
		// Hard parentheses are pure grouping. Unlike (), they carry no
		// addressing mode meaning: jmp [$1000] is an absolute jump while
		// jmp ($1000) is indirect (manual 4.5).
		leftExp = p.parseBracketExpression()
	case TOKEN_BUILTIN_MATH_FUNC, TOKEN_BUILTIN_STRING_FUNC, TOKEN_BUILTIN_FILE_FUNC, TOKEN_BUILTIN_3D_FUNC:
		leftExp = p.parseBuiltinFunction()
	case TOKEN_BUILTIN_MATH_CONST, TOKEN_BUILTIN_COLOR_CONST:
		leftExp = p.parseBuiltinConstant()
	case TOKEN_ILLEGAL:
		// Provide context-aware error message for illegal tokens
		if p.debugMode {
			log.Debug("ContextAwareParser: TOKEN_ILLEGAL encountered - Literal='%s', Line=%d, Column=%d",
				p.currentToken.Literal, p.currentToken.Line, p.currentToken.Column)
		}
		var message string
		if strings.HasPrefix(p.currentToken.Literal, "$") || strings.HasPrefix(p.currentToken.Literal, "#$") {
			// This is an invalid hex number like $NE, $GG, etc.
			message = fmt.Sprintf("Invalid hex value '%s' - hex values must only contain digits 0-9 and letters A-F", p.currentToken.Literal)
		} else {
			message = fmt.Sprintf("Illegal character sequence '%s'", p.currentToken.Literal)
		}
		p.addError(message, p.currentToken.Line, p.currentToken.Column)
		return nil
	default:
		p.addError(fmt.Sprintf("Unexpected token '%s' in expression", p.currentToken.Literal),
			p.currentToken.Line, p.currentToken.Column)
		return nil
	}

	// Parse infix expressions
	for p.peekToken != nil && p.peekToken.Type != TOKEN_EOF && precedence < p.peekPrecedence() {
		switch p.peekToken.Type {
		case TOKEN_PLUS, TOKEN_MINUS, TOKEN_SLASH, TOKEN_ASTERISK, TOKEN_EQUAL, TOKEN_DOT,
			TOKEN_LEFT_SHIFT, TOKEN_RIGHT_SHIFT,
			TOKEN_BITWISE_AND, TOKEN_BITWISE_OR, TOKEN_BITWISE_XOR,
			TOKEN_EQUAL_EQUAL, TOKEN_NOT_EQUAL,
			TOKEN_LESS, TOKEN_GREATER, TOKEN_LESS_EQUAL, TOKEN_GREATER_EQUAL,
			TOKEN_LOGICAL_AND, TOKEN_LOGICAL_OR:
			p.nextToken()
			leftExp = p.parseInfixExpression(leftExp)
		case TOKEN_QUESTION:
			p.nextToken()
			leftExp = p.parseTernaryExpression(leftExp)
		case TOKEN_LPAREN:
			p.nextToken()
			leftExp = p.parseCallExpression(leftExp)
		default:
			return leftExp
		}
	}

	return leftExp
}

// parseIdentifier parses an identifier
func (p *ContextAwareParser) parseIdentifier() Expression {
	return &Identifier{
		Token: tokenFrom(p.currentToken),
		Value: p.currentToken.Literal,
	}
}

// parseMultiLabelReference parses a multi-label reference (!label+ or !label-)
func (p *ContextAwareParser) parseMultiLabelReference() Expression {
	// Extract the label name from the literal
	// e.g., "!loop+" -> name="loop"
	//       "!skip-" -> name="skip"
	// Direction is preserved in Token.Type (TOKEN_MULTILABEL_FWD or TOKEN_MULTILABEL_BACK)
	literal := p.currentToken.Literal
	name := strings.TrimPrefix(literal, "!")
	// TrimRight, not TrimSuffix: repeating the sign skips labels, so "!loop++"
	// and the anonymous "!+++" both have more than one.
	name = strings.TrimRight(name, "+-")

	// Store the direction in the token literal for later analysis
	// We'll create an Identifier with metadata about the direction
	return &Identifier{
		Token: Token{
			Type:    p.currentToken.Type,
			Literal: p.currentToken.Literal, // Keep full literal like "!loop+"
			Line:    p.currentToken.Line,
			Column:  p.currentToken.Column,
		},
		Value: name, // Just the name without ! and +/-
	}
}

// parseIntegerLiteral parses numeric literals
func (p *ContextAwareParser) parseIntegerLiteral() Expression {
	lit := &IntegerLiteral{
		Token: tokenFrom(p.currentToken),
	}

	var val int64
	var err error
	literal := strings.TrimPrefix(p.currentToken.Literal, "#")

	switch p.currentToken.Type {
	case TOKEN_NUMBER_DEC:
		if strings.Contains(literal, ".") {
			floatVal, err := parseFloat(literal)
			if err == nil {
				val = int64(floatVal)
			}
		} else {
			val, err = parseInt(literal, 10)
		}
	case TOKEN_NUMBER_HEX:
		literal = strings.TrimPrefix(literal, "$")
		val, err = parseInt(literal, 16)
	case TOKEN_NUMBER_BIN:
		literal = strings.TrimPrefix(literal, "%")
		val, err = parseInt(literal, 2)
	}

	if err != nil {
		p.addError(fmt.Sprintf("Could not parse %s as integer", p.currentToken.Literal),
			p.currentToken.Line, p.currentToken.Column)
		return nil
	}

	lit.Value = val
	return lit
}

// parseProgramCounter parses the program counter (*) expression
func (p *ContextAwareParser) parseProgramCounter() Expression {
	return &ProgramCounterExpression{
		Token: tokenFrom(p.currentToken),
	}
}

// unquoteStringLiteral removes the surrounding double quotes of a string token.
func unquoteStringLiteral(literal string) string {
	if len(literal) >= 2 && literal[0] == '"' && literal[len(literal)-1] == '"' {
		return literal[1 : len(literal)-1]
	}
	return literal
}

// parseStringLiteral parses string literals
func (p *ContextAwareParser) parseStringLiteral() Expression {
	value := unquoteStringLiteral(p.currentToken.Literal)

	return &StringLiteral{
		Token: tokenFrom(p.currentToken),
		Value: value,
	}
}

// parsePrefixExpression parses prefix expressions like #$00, -1, <addr, >addr
func (p *ContextAwareParser) parsePrefixExpression() Expression {
	expression := &PrefixExpression{
		Token:    tokenFrom(p.currentToken),
		Operator: p.currentToken.Literal,
	}

	p.nextToken()
	expression.Right = p.parseExpression(PREFIX)

	return expression
}

// parseBracketExpression parses [expr], the hard parentheses of Kick Assembler.
// Around a single expression they only group; the result is the inner expression
// itself. "[1, 2]" is a list and "[start=$1000]" the parameters of a directive.
func (p *ContextAwareParser) parseBracketExpression() Expression {
	list := &ArrayExpression{Token: tokenFrom(p.currentToken)}
	if p.peekToken.Type == TOKEN_RBRACKET {
		p.nextToken()
		return list
	}
	p.nextToken() // skip [

	exp := p.parseExpression(LOWEST)
	if p.peekToken.Type == TOKEN_COMMA {
		list.Elements = append(list.Elements, exp)
		for p.peekToken.Type == TOKEN_COMMA {
			p.nextToken() // move to comma
			p.nextToken() // move past it
			list.Elements = append(list.Elements, p.parseExpression(LOWEST))
		}
		exp = list
	}

	if p.peekToken == nil || p.peekToken.Type != TOKEN_RBRACKET {
		p.addError("Expected ']' after expression", p.currentToken.Line, p.currentToken.Column)
		return exp
	}
	p.nextToken() // consume ]

	return exp
}

// parseTernaryExpression parses condition ? then : else. The condition has
// already been parsed and the parser sits on the '?'.
func (p *ContextAwareParser) parseTernaryExpression(condition Expression) Expression {
	exp := &TernaryExpression{
		Token:     tokenFrom(p.currentToken),
		Condition: condition,
	}

	p.nextToken()
	exp.Then = p.parseExpression(LOWEST)

	if p.peekToken == nil || p.peekToken.Type != TOKEN_COLON {
		p.addError("Expected ':' in conditional expression", p.currentToken.Line, p.currentToken.Column)
		return exp
	}
	p.nextToken() // move onto ':'
	p.nextToken() // move past ':'

	// Right associative: a ? b : c ? d : e groups as a ? b : (c ? d : e).
	exp.Else = p.parseExpression(TERNARY - 1)

	return exp
}

// parseGroupedExpression parses expressions in parentheses
// Also handles 6502 indirect addressing modes: ($80, x) and ($80), y
func (p *ContextAwareParser) parseGroupedExpression() Expression {
	openParen := tokenFrom(p.currentToken)
	openParenLine := p.currentToken.Line

	p.nextToken() // skip (

	exp := p.parseExpression(LOWEST)

	// Check for Indexed Indirect addressing: ($80, x)
	// If we see a comma here, it could be ($addr, x) addressing mode
	if p.peekToken != nil && p.peekToken.Type == TOKEN_COMMA {
		p.nextToken() // move to comma

		// Check if next token is X or Y register
		if p.peekToken != nil && p.peekToken.Type == TOKEN_IDENTIFIER {
			p.nextToken() // move to identifier
			indexReg := strings.ToUpper(p.currentToken.Literal)

			if indexReg == "X" || indexReg == "Y" {
				// This is Indexed Indirect addressing: ($addr, X)
				// Construct an InfixExpression with the address and register
				indirectExp := &InfixExpression{
					Token: Token{
						Type:    TOKEN_COMMA,
						Literal: ",",
						Line:    p.currentToken.Line,
						Column:  p.currentToken.Column,
					},
					Left:     exp,
					Operator: ",",
					Right: &Identifier{
						Token: Token{
							Type:    TOKEN_IDENTIFIER,
							Literal: indexReg,
							Line:    p.currentToken.Line,
							Column:  p.currentToken.Column,
						},
						Value: indexReg,
					},
				}

				// Now expect the closing )
				if p.peekToken == nil || p.peekToken.Type != TOKEN_RPAREN {
					p.addError("Expected ')' after indexed indirect addressing",
						p.currentToken.Line, p.currentToken.Column)
					return nil
				}

				p.nextToken() // consume )

				if p.debugMode {
					log.Debug("Parser: Parsed Indexed Indirect addressing (addr, %s) at Line %d",
						indexReg, openParenLine)
				}

				// Wrapped like every other parenthesised operand, otherwise
				// ($80,x) is indistinguishable from $80,x in the tree.
				return &GroupedExpression{Token: openParen, Expression: indirectExp}
			}
		}

		// Not a valid indexed indirect - report error
		p.addError(fmt.Sprintf("Expected 'X' or 'Y' after ',' in indirect addressing, got '%s'",
			p.currentToken.Literal), p.currentToken.Line, p.currentToken.Column)
		return nil
	}

	// Normal grouped expression or regular indirect: ($addr) or ($addr), y
	if p.peekToken == nil || p.peekToken.Type != TOKEN_RPAREN {
		p.addError("Expected ')' after expression", p.currentToken.Line, p.currentToken.Column)
		return nil
	}

	p.nextToken() // consume )

	// The parentheses are kept in the tree. Dropping them made jmp ($1000)
	// indistinguishable from jmp $1000, which are different instructions:
	// the first is indirect, the second absolute (manual 4.5).
	return &GroupedExpression{Token: openParen, Expression: exp}
}

// parseInfixExpression parses infix expressions like a + b
func (p *ContextAwareParser) parseInfixExpression(left Expression) Expression {
	expression := &InfixExpression{
		Token:    tokenFrom(p.currentToken),
		Operator: p.currentToken.Literal,
		Left:     left,
	}

	precedence := p.curPrecedence()
	p.nextToken()
	if p.isPostfixOperator(expression.Token) {
		return left // i++ and i-- have the value of i
	}
	expression.Right = p.parseExpression(precedence)

	return expression
}

// isPostfixOperator tells whether first and the current token form a ++ or --
// with no operand behind it.
func (p *ContextAwareParser) isPostfixOperator(first Token) bool {
	second := p.currentToken
	if (first.Type != TOKEN_PLUS && first.Type != TOKEN_MINUS) || second.Type != first.Type ||
		second.Line != first.Line || second.Column != first.Column+1 {
		return false
	}
	switch p.peekToken.Type {
	case TOKEN_EOF, TOKEN_COMMENT, TOKEN_COMMENT_BLOCK, TOKEN_RBRACE, TOKEN_RPAREN, TOKEN_RBRACKET, TOKEN_COMMA, TOKEN_SEMICOLON:
		return true
	}
	return p.peekToken.Line != second.Line
}

// parseCallExpression parses function calls
func (p *ContextAwareParser) parseCallExpression(function Expression) Expression {
	exp := &CallExpression{
		Kind:     Function,
		Token:    tokenFrom(p.currentToken),
		Function: function,
	}

	exp.Arguments = p.parseExpressionList(TOKEN_RPAREN)

	return exp
}

// parseBuiltinFunction parses built-in function calls
func (p *ContextAwareParser) parseBuiltinFunction() Expression {
	funcToken := tokenFrom(p.currentToken)

	if p.peekToken == nil || p.peekToken.Type != TOKEN_LPAREN {
		p.addError(fmt.Sprintf("Expected '(' after function '%s'", p.currentToken.Literal),
			p.currentToken.Line, p.currentToken.Column)
		return nil
	}

	p.nextToken() // move to LPAREN

	callExp := &CallExpression{
		Kind:     Function,
		Token:    funcToken,
		Function: &Identifier{Token: funcToken, Value: funcToken.Literal},
	}

	callExp.Arguments = p.parseExpressionList(TOKEN_RPAREN)

	return callExp
}

// parseBuiltinConstant parses built-in constants
func (p *ContextAwareParser) parseBuiltinConstant() Expression {
	return &Identifier{
		Token: tokenFrom(p.currentToken),
		Value: p.currentToken.Literal,
	}
}

// parseExpressionList parses a comma-separated list of expressions
func (p *ContextAwareParser) parseExpressionList(end TokenType) []Expression {
	list := []Expression{}

	if p.peekToken != nil && p.peekToken.Type == end {
		p.nextToken()
		return list
	}

	p.nextToken()
	list = append(list, p.parseExpression(LOWEST))

	for p.peekToken != nil && p.peekToken.Type == TOKEN_COMMA {
		p.nextToken() // move to current expression end
		p.nextToken() // move past comma

		if p.currentToken.Type == end {
			break
		}

		list = append(list, p.parseExpression(LOWEST))
	}

	if p.peekToken != nil && p.peekToken.Type == end {
		p.nextToken()
	}

	return list
}

// Precedence helpers

func (p *ContextAwareParser) peekPrecedence() int {
	if p.peekToken == nil {
		return LOWEST
	}
	return precedences[p.peekToken.Type]
}

func (p *ContextAwareParser) curPrecedence() int {
	if p.currentToken == nil {
		return LOWEST
	}
	return precedences[p.currentToken.Type]
}

// parseEncodingDirective handles .encoding "string"
// Format: .encoding "petscii_upper"
func (p *ContextAwareParser) parseEncodingDirective() *DirectiveStatement {
	directiveName := strings.ToLower(p.currentToken.Literal)
	directiveToken := p.currentToken

	stmt := &DirectiveStatement{
		Token: tokenFrom(directiveToken),
		Name: &Identifier{
			Token: Token{
				Type:    directiveToken.Type,
				Literal: directiveName,
				Line:    directiveToken.Line,
				Column:  directiveToken.Column,
			},
			Value: directiveName,
		},
	}

	// Move to next token (should be string)
	p.nextToken()

	// Expect string literal
	if p.currentToken.Type == TOKEN_STRING {
		// Remove quotes from string value
		value := p.currentToken.Literal
		if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
			value = value[1 : len(value)-1]
		}

		stmt.Value = &StringLiteral{
			Token: tokenFrom(p.currentToken),
			Value: value,
		}
	} else {
		// Error: expected string
		p.addError("Expected string literal after .encoding directive", p.currentToken.Line, p.currentToken.Column)
	}

	if p.debugMode {
		log.Debug("ContextAwareParser: Parsed .encoding directive with value '%s' at Line %d",
			p.currentToken.Literal, stmt.Token.Line)
	}

	return stmt
}

// parseDefineDirective handles preprocessor directives
// Format: #define DEBUG, #import "file.asm", #importonce, #if EXPR, #elif EXPR, #else, #endif
func (p *ContextAwareParser) parseDefineDirective() *DirectiveStatement {
	directiveName := strings.ToLower(p.currentToken.Literal)
	directiveToken := p.currentToken

	stmt := &DirectiveStatement{
		Token: tokenFrom(directiveToken),
	}

	// Directives that take no arguments
	if directiveName == "#importonce" || directiveName == "#else" || directiveName == "#endif" {
		if p.debugMode {
			log.Debug("ContextAwareParser: Parsed %s directive at Line %d", directiveName, stmt.Token.Line)
		}
		return stmt
	}

	// Directives that take an expression argument (#if, #elif)
	if directiveName == "#if" || directiveName == "#elif" {
		// Check if next token is on the same line
		if p.peekToken == nil || p.peekToken.Line != directiveToken.Line {
			p.addError(fmt.Sprintf("Expected expression after %s directive", directiveName), directiveToken.Line, directiveToken.Column)
			return stmt
		}
		// The condition is a full boolean expression, not a single symbol:
		// "#if !DEBUG && !COMPLICATED" is valid (manual 8.5). Consuming only
		// one token left the rest of the line to be parsed as a statement.
		p.nextToken()
		stmt.Value = p.parseExpression(LOWEST)

		// Keep Name for the common "#if SYMBOL" form so the analyzer can still
		// report on the symbol itself.
		if ident, ok := stmt.Value.(*Identifier); ok {
			stmt.Name = &Identifier{Token: ident.Token, Value: ident.Value}
		}

		if p.debugMode {
			log.Debug("ContextAwareParser: Parsed %s directive at Line %d", directiveName, stmt.Token.Line)
		}
		return stmt
	}

	// Check if next token is on the same line using peekToken (don't consume it yet)
	if p.peekToken == nil || p.peekToken.Line != directiveToken.Line {
		// No argument on same line - this is an error
		p.addError(fmt.Sprintf("Expected argument after %s directive", directiveName), directiveToken.Line, directiveToken.Column)
		stmt.Name = nil
		stmt.Value = nil
		// Don't call nextToken() - let ParseProgram() handle it
		return stmt
	}

	// Argument is on same line, safe to consume it
	p.nextToken()

	// Different preprocessor directives have different requirements:
	// #import, #importif: expect string (filename)
	// #define, #undef: expect identifier (symbol name)
	if directiveName == "#import" || directiveName == "#importif" {
		// #importif takes a condition before the filename:
		// "#importif DEBUG&&STANDALONE \"UpstartWithDebug.asm\"" (manual 8.5).
		// The condition is parsed so it does not end up being read as the
		// filename, but it is not evaluated: the import is always followed, so
		// that symbols behind it stay known.
		if directiveName == "#importif" && p.currentToken.Type != TOKEN_STRING {
			stmt.Name = nil
			condition := p.parseExpression(LOWEST)
			_ = condition
			if p.peekToken != nil && p.peekToken.Type == TOKEN_STRING {
				p.nextToken()
			}
		}

		// Expect string literal (filename)
		if p.currentToken.Type == TOKEN_STRING {
			stmt.Value = &StringLiteral{
				Token: tokenFrom(p.currentToken),
				// Without the quotes: the value is a path, and #encoding
				// already strips them. Import resolution relies on it.
				Value: unquoteStringLiteral(p.currentToken.Literal),
			}
			stmt.Name = nil // No symbol name for import
		} else {
			// Error: expected filename string
			p.addError(fmt.Sprintf("Expected filename string after %s directive", directiveName), directiveToken.Line, directiveToken.Column)
			// Use empty string as fallback
			stmt.Value = &StringLiteral{
				Token: Token{
					Type:    TOKEN_STRING,
					Literal: "",
					Line:    directiveToken.Line,
					Column:  directiveToken.Column,
				},
				Value: "",
			}
			stmt.Name = nil
		}
	} else {
		// #define, #undef: expect identifier (symbol name)
		if p.currentToken.Type == TOKEN_IDENTIFIER {
			stmt.Name = &Identifier{
				Token: tokenFrom(p.currentToken),
				Value: p.currentToken.Literal,
			}
			// No value for #define/#undef - just the symbol name
			stmt.Value = nil
		} else {
			// Error: expected identifier
			p.addError(fmt.Sprintf("Expected identifier after %s directive", directiveName), directiveToken.Line, directiveToken.Column)
			// Leave Name as nil to skip processing in analyzer
			stmt.Name = nil
			stmt.Value = nil
		}
	}

	if p.debugMode {
		if stmt.Name != nil {
			log.Debug("ContextAwareParser: Parsed %s directive for symbol '%s' at Line %d",
				directiveName, stmt.Name.Value, stmt.Token.Line)
		} else if stmt.Value != nil {
			log.Debug("ContextAwareParser: Parsed %s directive for file at Line %d",
				directiveName, stmt.Token.Line)
		}
	}

	return stmt
}

// parseImportDirective handles .import directive for data files
// Format: .import binary "data.bin"
//
//	.import c64 "music.sid"
//	.import text "file.txt"
//
// Note: For source files use #import (preprocessor directive)
func (p *ContextAwareParser) parseImportDirective() *DirectiveStatement {
	directiveName := strings.ToLower(p.currentToken.Literal)
	directiveToken := p.currentToken

	stmt := &DirectiveStatement{
		Token: tokenFrom(directiveToken),
		Name: &Identifier{
			Token: Token{
				Type:    directiveToken.Type,
				Literal: directiveName,
				Line:    directiveToken.Line,
				Column:  directiveToken.Column,
			},
			Value: directiveName,
		},
	}

	// Move to next token (should be keyword: source, binary, c64)
	p.nextToken()

	var importType string
	if p.currentToken.Type == TOKEN_IDENTIFIER {
		importType = strings.ToLower(p.currentToken.Literal)
		// Valid import types for .import (data files only)
		if importType != "binary" && importType != "c64" && importType != "text" {
			if importType == "source" {
				p.addError("Invalid import type 'source' for .import directive. Use #import for source files", p.currentToken.Line, p.currentToken.Column)
			} else {
				p.addError(fmt.Sprintf("Invalid import type '%s', expected 'binary', 'c64', or 'text'", importType), p.currentToken.Line, p.currentToken.Column)
			}
		}
		p.nextToken() // Move to string
	}

	// Expect string literal (filename)
	if p.currentToken.Type == TOKEN_STRING {
		// Create an array expression to store both import type and filename
		elements := []Expression{}

		// Add import type as first element (if present)
		if importType != "" {
			elements = append(elements, &Identifier{
				Token: Token{
					Type:    TOKEN_IDENTIFIER,
					Literal: importType,
					Line:    p.currentToken.Line,
					Column:  p.currentToken.Column,
				},
				Value: importType,
			})
		}

		// Add filename as second element
		// Remove quotes from string value
		value := p.currentToken.Literal
		if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
			value = value[1 : len(value)-1]
		}

		elements = append(elements, &StringLiteral{
			Token: tokenFrom(p.currentToken),
			Value: value,
		})

		stmt.Value = &ArrayExpression{
			Token:    tokenFrom(directiveToken),
			Elements: elements,
		}
	} else {
		// Error: expected string
		p.addError("Expected string literal (filename) in .import directive", p.currentToken.Line, p.currentToken.Column)
	}

	if p.debugMode {
		log.Debug("ContextAwareParser: Parsed .import directive at Line %d", stmt.Token.Line)
	}

	return stmt
}

// parseFunctionDirective handles .function name(params) { ... }
// Format: .function getColor(x) { .return Colors.RED }
func (p *ContextAwareParser) parseFunctionDirective() *DirectiveStatement {
	directiveName := strings.ToLower(p.currentToken.Literal)
	directiveToken := p.currentToken

	stmt := &DirectiveStatement{
		Token: tokenFrom(directiveToken),
	}

	// Move to next token (should be function name)
	p.nextToken()
	stmt.Root = p.acceptRootMarker()

	// Expect identifier (function name)
	if p.currentToken.Type == TOKEN_IDENTIFIER {
		stmt.Name = &Identifier{
			Token: tokenFrom(p.currentToken),
			Value: p.currentToken.Literal,
		}
		p.nextToken() // Move to parameter list or block
	} else {
		p.addError(fmt.Sprintf("Expected function name after %s directive", directiveName), p.currentToken.Line, p.currentToken.Column)
		return stmt
	}

	// Parse parameter list if present: (param1, param2, ...)
	if p.currentToken.Type == TOKEN_LPAREN {
		stmt.Parameters = p.parseParameterList()
		// parseParameterList leaves us at the closing ), so move to next token
		p.nextToken()
	}

	// Parse block if present: { ... }
	if p.currentToken.Type == TOKEN_LBRACE {
		stmt.Block = p.parseBlockStatement()
	} else {
		p.addError(fmt.Sprintf("Expected '{' after %s directive", directiveName), p.currentToken.Line, p.currentToken.Column)
	}

	if p.debugMode {
		log.Debug("ContextAwareParser: Parsed .function directive '%s' at Line %d", stmt.Name.Value, stmt.Token.Line)
	}

	return stmt
}

// parseMacroDirective handles .macro name(params) { ... }
// Format: .macro clearScreen() { lda #$20 }
func (p *ContextAwareParser) parseMacroDirective() *DirectiveStatement {
	directiveName := strings.ToLower(p.currentToken.Literal)
	directiveToken := p.currentToken

	stmt := &DirectiveStatement{
		Token: tokenFrom(directiveToken),
	}

	// Move to next token (should be macro name)
	p.nextToken()
	stmt.Root = p.acceptRootMarker()

	// Expect identifier (macro name)
	if p.currentToken.Type == TOKEN_IDENTIFIER {
		stmt.Name = &Identifier{
			Token: tokenFrom(p.currentToken),
			Value: p.currentToken.Literal,
		}
		p.nextToken() // Move to parameter list or block
	} else {
		p.addError(fmt.Sprintf("Expected macro name after %s directive", directiveName), p.currentToken.Line, p.currentToken.Column)
		return stmt
	}

	// Parse parameter list if present: (param1, param2, ...)
	if p.currentToken.Type == TOKEN_LPAREN {
		stmt.Parameters = p.parseParameterList()
		// parseParameterList leaves us at the closing ), so move to next token
		p.nextToken()
	}

	// Parse block if present: { ... }
	if p.currentToken.Type == TOKEN_LBRACE {
		stmt.Block = p.parseBlockStatement()
	} else {
		p.addError(fmt.Sprintf("Expected '{' after %s directive", directiveName), p.currentToken.Line, p.currentToken.Column)
	}

	if p.debugMode {
		log.Debug("ContextAwareParser: Parsed .macro directive '%s' at Line %d", stmt.Name.Value, stmt.Token.Line)
	}

	return stmt
}

// parsePseudocommandDirective handles .pseudocommand name param1 : param2 : param3 { ... }
// Format: .pseudocommand mov src : dst { lda src; sta dst }
// Pseudocommands use colon-separated parameters instead of parenthesized comma-separated
func (p *ContextAwareParser) parsePseudocommandDirective() *DirectiveStatement {
	directiveName := strings.ToLower(p.currentToken.Literal)
	directiveToken := p.currentToken

	stmt := &DirectiveStatement{
		Token: tokenFrom(directiveToken),
	}

	// Move to next token (should be pseudocommand name)
	p.nextToken()
	stmt.Root = p.acceptRootMarker()

	// Expect identifier (pseudocommand name)
	if p.currentToken.Type == TOKEN_IDENTIFIER {
		stmt.Name = &Identifier{
			Token: tokenFrom(p.currentToken),
			Value: p.currentToken.Literal,
		}
		p.nextToken() // Move to parameter list or block
	} else {
		p.addError(fmt.Sprintf("Expected pseudocommand name after %s directive", directiveName), p.currentToken.Line, p.currentToken.Column)
		return stmt
	}

	// Parse colon-separated parameter list: param1 : param2 : param3
	// Stop when we hit '{'
	if p.currentToken.Type != TOKEN_LBRACE {
		stmt.Parameters = p.parseColonSeparatedParameterList()
	}

	// Parse block if present: { ... }
	if p.currentToken.Type == TOKEN_LBRACE {
		p.typeChecks = map[string]bool{}
		stmt.Block = p.parseBlockStatement()
		// A body that asks for the type of a parameter copes with a missing one
		stmt.Optional = p.typeChecks
	} else {
		p.addError(fmt.Sprintf("Expected '{' after %s directive", directiveName), p.currentToken.Line, p.currentToken.Column)
	}

	if p.debugMode {
		log.Debug("ContextAwareParser: Parsed .pseudocommand directive '%s' with %d parameters at Line %d",
			stmt.Name.Value, len(stmt.Parameters), stmt.Token.Line)
	}

	return stmt
}

// parseNamespaceDirective handles .namespace name { ... }
// Format: .namespace utils { ... }
// Namespaces have no parameters, just a name and a block
func (p *ContextAwareParser) parseNamespaceDirective() *DirectiveStatement {
	directiveName := strings.ToLower(p.currentToken.Literal)
	directiveToken := p.currentToken

	stmt := &DirectiveStatement{
		Token: tokenFrom(directiveToken),
	}

	// Move to next token (should be namespace name)
	p.nextToken()

	// Expect identifier (namespace name)
	if p.currentToken.Type == TOKEN_IDENTIFIER {
		stmt.Name = &Identifier{
			Token: tokenFrom(p.currentToken),
			Value: p.currentToken.Literal,
		}
		p.nextToken() // Move to block
	} else {
		p.addError(fmt.Sprintf("Expected namespace name after %s directive", directiveName), p.currentToken.Line, p.currentToken.Column)
		return stmt
	}

	// Parse block: { ... }
	if p.currentToken.Type == TOKEN_LBRACE {
		stmt.Block = p.parseBlockStatement()
	} else {
		p.addError(fmt.Sprintf("Expected '{' after %s directive", directiveName), p.currentToken.Line, p.currentToken.Column)
	}

	if p.debugMode {
		log.Debug("ContextAwareParser: Parsed .namespace directive '%s' at Line %d", stmt.Name.Value, stmt.Token.Line)
	}

	return stmt
}

// parseEnumDirective handles .enum name { members }
// Format: .enum Colors { BLACK = 0, WHITE = 1 }
func (p *ContextAwareParser) parseEnumDirective() *DirectiveStatement {
	directiveName := strings.ToLower(p.currentToken.Literal)
	directiveToken := p.currentToken

	stmt := &DirectiveStatement{
		Token: tokenFrom(directiveToken),
	}

	// Move to next token (should be opening brace '{')
	// NOTE: .enum has NO name in Kick Assembler - format is always .enum { ... }
	p.nextToken()

	// Parse enum block: { ... }
	if p.currentToken.Type == TOKEN_LBRACE {
		stmt.Block = p.parseEnumBlock()
	} else {
		p.addError(fmt.Sprintf("Expected '{' after %s directive", directiveName), p.currentToken.Line, p.currentToken.Column)
	}

	if p.debugMode {
		log.Debug("ContextAwareParser: Parsed .enum directive at Line %d", stmt.Token.Line)
	}

	return stmt
}

// parseStructDirective handles .struct name { member, member }
// The members are only names inside a value, so no symbols come from them.
func (p *ContextAwareParser) parseStructDirective() *DirectiveStatement {
	token := tokenFrom(p.currentToken)
	stmt := &DirectiveStatement{
		Token: token,
		Name:  &Identifier{Token: token, Value: strings.ToLower(token.Literal)},
	}

	p.nextToken()
	if p.currentToken.Type != TOKEN_IDENTIFIER {
		p.addError("Expected struct name after .struct directive", p.currentToken.Line, p.currentToken.Column)
		return stmt
	}
	p.nextToken()
	if p.currentToken.Type != TOKEN_LBRACE {
		p.addError("Expected '{' after .struct directive", p.currentToken.Line, p.currentToken.Column)
		return stmt
	}
	p.parseEnumBlock()

	return stmt
}

// acceptRootMarker skips the '@' that puts a definition in the root scope.
func (p *ContextAwareParser) acceptRootMarker() bool {
	if p.currentToken.Type != TOKEN_AT {
		return false
	}
	p.nextToken()
	return true
}

// parseParameterList parses (param1, param2, ...)
// Returns the parameter list and leaves the parser at the closing )
func (p *ContextAwareParser) parseParameterList() []*Identifier {
	params := []*Identifier{}

	p.nextToken() // Skip opening (

	// Empty parameter list
	if p.currentToken.Type == TOKEN_RPAREN {
		return params
	}

	// Parse first parameter
	if p.currentToken.Type == TOKEN_IDENTIFIER {
		params = append(params, &Identifier{
			Token: tokenFrom(p.currentToken),
			Value: p.currentToken.Literal,
		})
		p.nextToken()
	}

	// Parse remaining parameters: , param2, param3, ...
	for p.currentToken.Type == TOKEN_COMMA {
		p.nextToken() // Skip comma

		if p.currentToken.Type == TOKEN_IDENTIFIER {
			params = append(params, &Identifier{
				Token: tokenFrom(p.currentToken),
				Value: p.currentToken.Literal,
			})
			p.nextToken()
		} else {
			p.addError("Expected parameter name after ','", p.currentToken.Line, p.currentToken.Column)
			break
		}
	}

	// Expect closing )
	if p.currentToken.Type != TOKEN_RPAREN {
		p.addError("Expected ')' after parameter list", p.currentToken.Line, p.currentToken.Column)
	}

	return params
}

// parseColonSeparatedParameterList parses param1 : param2 : param3
// Used by .pseudocommand directive
// Returns the parameter list and leaves the parser at the '{'
func (p *ContextAwareParser) parseColonSeparatedParameterList() []*Identifier {
	params := []*Identifier{}

	// Empty parameter list (directly followed by '{')
	if p.currentToken.Type == TOKEN_LBRACE {
		return params
	}

	// Parse first parameter
	if p.currentToken.Type == TOKEN_IDENTIFIER {
		params = append(params, &Identifier{
			Token: tokenFrom(p.currentToken),
			Value: p.currentToken.Literal,
		})
		p.nextToken()
	}

	// Parse remaining parameters: : param2 : param3 ...
	for p.currentToken.Type == TOKEN_COLON {
		p.nextToken() // Skip colon

		if p.currentToken.Type == TOKEN_IDENTIFIER {
			params = append(params, &Identifier{
				Token: tokenFrom(p.currentToken),
				Value: p.currentToken.Literal,
			})
			p.nextToken()
		} else {
			p.addError("Expected parameter name after ':'", p.currentToken.Line, p.currentToken.Column)
			break
		}
	}

	// currentToken should now be at '{' or error
	if p.currentToken.Type != TOKEN_LBRACE {
		p.addError("Expected '{' after parameter list", p.currentToken.Line, p.currentToken.Column)
	}

	return params
}

// parseMacroOrFunctionCallStatement parses macro/function calls as statements
// Format: macroName(arg1, arg2, ...)
func (p *ContextAwareParser) parseMacroOrFunctionCallStatement() Statement {
	// Current token is the identifier (macro/function name)
	nameToken := tokenFrom(p.currentToken)

	functionIdent := &Identifier{
		Token: nameToken,
		Value: p.currentToken.Literal,
	}

	// Move to LPAREN
	p.nextToken()

	// Parse as CallExpression
	callExpr := &CallExpression{
		Kind:     Macro,
		Token:    nameToken,
		Function: functionIdent,
	}

	// Parse arguments
	callExpr.Arguments = p.parseExpressionList(TOKEN_RPAREN)

	// Wrap in ExpressionStatement
	stmt := &ExpressionStatement{
		Token:      nameToken,
		Expression: callExpr,
	}

	// Always log macro/function calls for debugging
	log.Debug("ContextAwareParser: Parsed macro/function call '%s' with %d arguments at Line %d",
		functionIdent.Value, len(callExpr.Arguments), nameToken.Line)

	return stmt
}

// parsePseudocommandCallStatement parses pseudocommand calls as statements
// Format: pseudocmdName arg1 : arg2 : arg3
// Pseudocommands use colon-separated arguments instead of comma-separated
func (p *ContextAwareParser) parsePseudocommandCallStatement() Statement {
	// Current token is the identifier (pseudocommand name)
	nameToken := tokenFrom(p.currentToken)

	pseudocmdIdent := &Identifier{
		Token: nameToken,
		Value: p.currentToken.Literal,
	}

	// Parse colon-separated arguments. Each of them may be empty: "mov : $80"
	arguments := []Expression{}
	colonFollows := func() bool {
		return p.peekToken.Type == TOKEN_COLON && p.peekToken.Line == nameToken.Line
	}
	argumentFollows := func() bool {
		switch p.peekToken.Type {
		case TOKEN_COLON, TOKEN_RBRACE, TOKEN_COMMENT, TOKEN_COMMENT_BLOCK, TOKEN_ELSE, TOKEN_EOF:
			return false
		}
		return p.peekToken.Line == nameToken.Line
	}
	for argumentFollows() || colonFollows() {
		var argument Expression
		if argumentFollows() {
			p.nextToken()
			argument = p.parseOperand()
		}
		arguments = append(arguments, argument)
		if !colonFollows() {
			break
		}
		p.nextToken() // move to ':'
		if !argumentFollows() && !colonFollows() {
			arguments = append(arguments, nil)
		}
	}

	// Create CallExpression for pseudocommand
	callExpr := &CallExpression{
		Kind:      PseudoCommand,
		Token:     nameToken,
		Function:  pseudocmdIdent,
		Arguments: arguments,
	}

	// Wrap in ExpressionStatement
	stmt := &ExpressionStatement{
		Token:      nameToken,
		Expression: callExpr,
	}

	log.Debug("ContextAwareParser: Parsed pseudocommand call '%s' with %d arguments at Line %d",
		pseudocmdIdent.Value, len(arguments), nameToken.Line)

	return stmt
}

// Helper functions for parsing

func parseInt(s string, base int) (int64, error) {
	return strconv.ParseInt(s, base, 64)
}

func parseFloat(s string) (float64, error) {
	return strconv.ParseFloat(s, 64)
}

// ============================================================================
// SYMBOL TREE BUILDING (from old parser.go - to be refactored)
// ============================================================================

// scopeBuilder holds the state for the scope construction phase
type scopeBuilder struct {
	diagnostics []Diagnostic
	root        *Scope
	branch      string // the branches of #if around the current statement
	ifCount     int
}

// blockEndLine returns the zero based line the block closes on, or a line far
// beyond the document when the block ran to the end of the file.
func blockEndLine(block *BlockStatement) int {
	if block == nil || block.EndToken.Type == TOKEN_EOF || block.EndToken.Line <= 0 {
		return 999999
	}
	return block.EndToken.Line - 1
}

// documentOf returns the document a token comes from. Only the tokens of a
// translation unit carry one.
func documentOf(token Token, scope *Scope) string {
	if token.File != "" {
		return token.File
	}
	return scope.Uri
}

// buildBlockScope builds the scope of a block that belongs to no named
// directive (manual 4.3). previous is the statement in front of it: a label
// there names the scope, and some directives share the surrounding one.
func (sb *scopeBuilder) buildBlockScope(block *BlockStatement, previous Statement, currentScope *Scope) {
	name := "{}"
	switch node := previous.(type) {
	case *LabelStatement:
		if node.Token.Type == TOKEN_LABEL && node.Name != nil {
			name = normalizeLabel(node.Name.Value)
		}
	case *DirectiveStatement:
		if ctx := GetProcessorContext(); ctx != nil {
			if info := ctx.GetDirectiveInfo(strings.ToLower(node.Token.Literal)); info != nil && info.SharesScope {
				sb.buildScope(block.Statements, currentScope)
				return
			}
		}
	}

	scope := NewRootScope(documentOf(block.Token, currentScope))
	scope.Name = name
	scope.Range = Range{
		Start: Position{Line: block.Token.Line - 1, Character: block.Token.Column - 1},
		End:   Position{Line: blockEndLine(block), Character: block.EndToken.Column},
	}
	sb.buildScope(block.Statements, scope)
	if len(scope.Symbols) > 0 || len(scope.Children) > 0 {
		currentScope.AddChildScope(scope)
		block.Scope = scope
	}
}

// definitionScope returns the scope a name is defined in: the current one, or
// the root for a name marked with '@'.
func (sb *scopeBuilder) definitionScope(current *Scope, root bool) *Scope {
	if root {
		return sb.root
	}
	return current
}

// enterBranch keeps track of the branch of #if the next statements belong to.
func (sb *scopeBuilder) enterBranch(directive string) {
	outer := sb.branch[:strings.LastIndex(sb.branch, "/")+1]
	switch directive {
	case "#if":
		sb.ifCount++
		sb.branch += fmt.Sprintf("/%d", sb.ifCount)
	case "#elif", "#else":
		if outer != "" {
			sb.branch += "+"
		}
	case "#endif":
		sb.branch = strings.TrimSuffix(outer, "/")
	}
}

// buildScopeFromAST walks the AST and builds the Scope/Symbol tree.
func buildScopeFromAST(program *Program, uri string) (*Scope, []Diagnostic) {
	rootScope := NewRootScope(uri)
	if program == nil {
		log.Warn("buildScopeFromAST: program is nil")
		return rootScope, []Diagnostic{}
	}

	builder := &scopeBuilder{root: rootScope}
	builder.buildScope(program.Statements, rootScope)
	return rootScope, builder.diagnostics
}

func (sb *scopeBuilder) buildScope(statements []Statement, currentScope *Scope) {
	if statements == nil {
		log.Debug("buildScope: statements is nil")
		return
	}

	for i, statement := range statements {
		if statement == nil {
			log.Debug("buildScope: Encountered a nil statement, skipping.")
			continue
		}

		switch stmt := statement.(type) {
		case *InstructionStatement:
			// Skip - instructions don't create symbols
			continue

		case *BlockStatement:
			var previous Statement
			if i > 0 {
				previous = statements[i-1]
			}
			sb.buildBlockScope(stmt, previous, currentScope)

		case *LabelStatement:
			if stmt.Name == nil {
				log.Debug("buildScope: LabelStatement has nil Name, skipping.")
				continue
			}
			if stmt.Token.Line <= 0 || stmt.Token.Column <= 0 {
				log.Debug("buildScope: LabelStatement has invalid token position, using defaults")
				stmt.Token.Line = 1
				stmt.Token.Column = 1
			}

			// Check if this is a multi-label or regular label based on token type
			symbolKind := Label
			if stmt.Token.Type == TOKEN_MULTILABEL {
				symbolKind = MultiLabel
			}

			symbol := &Symbol{
				Name: stmt.Name.Value,
				Kind: symbolKind,
				Position: Position{
					Line:      stmt.Token.Line - 1,
					Character: stmt.Token.Column - 1,
				},
				URI:    stmt.Token.File,
				Scope:  sb.definitionScope(currentScope, stmt.Root),
				Branch: sb.branch,
			}

			// For multi-labels, we allow duplicates by using unique names
			// Store as "name#line" to make each instance unique
			if symbolKind == MultiLabel {
				uniqueName := fmt.Sprintf("%s#%d", symbol.Name, stmt.Token.Line)
				symbol.Name = uniqueName
				currentScope.Symbols[uniqueName] = symbol
			} else if err := symbol.Scope.AddSymbol(symbol); err != nil {
				diagnostic := Diagnostic{
					Severity: SeverityError,
					Range:    Range{Start: symbol.Position, End: Position{Line: symbol.Position.Line, Character: symbol.Position.Character + len(symbol.Name)}},
					Message:  err.Error(),
					Source:   "parser",
					URI:      symbol.URI,
				}
				sb.diagnostics = append(sb.diagnostics, diagnostic)
			}

		case *DirectiveStatement:
			if stmt == nil {
				log.Debug("buildScope: DirectiveStatement is nil, skipping")
				continue
			}

			directiveName := strings.ToLower(stmt.Token.Literal)
			sb.enterBranch(directiveName)

			// .enum doesn't have a Name, but needs to process its block for constants
			if stmt.Name == nil {
				if directiveName == ".enum" && stmt.Block != nil && stmt.Block.Statements != nil {
					log.Debug("buildScope: Processing .enum block")
					sb.buildScope(stmt.Block.Statements, currentScope)
				} else {
					log.Debug("buildScope: DirectiveStatement '%s' has no name, skipping", stmt.Token.Literal)
				}
				continue
			}

			log.Debug("buildScope: Processing DirectiveStatement '%s' with name '%s'", stmt.Token.Literal, stmt.Name.Value)

			if stmt.Name.Token.Type == 0 {
				stmt.Name.Token = Token{Type: TOKEN_IDENTIFIER, Literal: stmt.Name.Value, Line: 1, Column: 1}
			}
			if stmt.Name.Token.Line <= 0 || stmt.Name.Token.Column <= 0 {
				stmt.Name.Token.Line = 1
				stmt.Name.Token.Column = 1
			}

			var kind SymbolKind
			var params []string
			var signature string

			// The symbol kind follows from the directive, not from whether a
			// value or a block happens to be present. Deriving it from the
			// shape of the statement used to drop ".label name = value"
			// (has a value, so it never reached the .label branch) and enum
			// members without an explicit value (neither value nor block).
			switch directiveName {
			case ".const", "const":
				kind = Constant
			case ".var", "var":
				kind = Variable
			case ".label", "label":
				kind = Label
			case ".function":
				kind = Function
			case ".macro":
				kind = Macro
			case ".pseudocommand":
				kind = PseudoCommand
			case ".namespace":
				kind = Namespace
			default:
				kind = UnknownSymbol
			}

			if kind != UnknownSymbol && stmt.Block != nil && stmt.Parameters != nil {
				for _, p := range stmt.Parameters {
					if p != nil {
						params = append(params, p.Value)
					}
				}
				signature = fmt.Sprintf("%s(%s)", stmt.Name.Value, strings.Join(params, ", "))
			}

			if kind != UnknownSymbol {
				log.Debug("buildScope: Creating symbol for directive '%s' with name '%s'", stmt.Token.Literal, stmt.Name.Value)
				value := ""
				if stmt.Value != nil {
					value = stmt.Value.TokenLiteral()
				}
				symbol := &Symbol{
					Name:      stmt.Name.Value,
					Kind:      kind,
					Value:     value,
					Params:    params,
					Signature: signature,
					Position: Position{
						Line:      stmt.Name.Token.Line - 1,
						Character: stmt.Name.Token.Column - 1,
					},
					URI:      stmt.Name.Token.File,
					Scope:    sb.definitionScope(currentScope, stmt.Root),
					Optional: stmt.Optional,
					Branch:   sb.branch,
				}
				// A namespace may be declared more than once; the later
				// declaration continues the existing namespace (manual 9.3),
				// so a repeated name is not an error there.
				if err := symbol.Scope.AddSymbol(symbol); err != nil && kind != Namespace {
					diagnostic := Diagnostic{
						Severity: SeverityError,
						Range:    Range{Start: symbol.Position, End: Position{Line: symbol.Position.Line, Character: symbol.Position.Character + len(symbol.Name)}},
						Message:  err.Error(),
						Source:   "parser",
						URI:      symbol.URI,
					}
					sb.diagnostics = append(sb.diagnostics, diagnostic)
				}
			}

			// Process blocks for directives that create scopes or contain statements
			if stmt.Block != nil && stmt.Block.Statements != nil {
				if directiveName == ".namespace" && stmt.Name != nil {
					// Create new scope for namespace
					endLine := stmt.Name.Token.Line - 1
					endChar := stmt.Name.Token.Column - 1
					if stmt.Block.EndToken.Type != TOKEN_EOF {
						endLine = stmt.Block.EndToken.Line - 1
						endChar = stmt.Block.EndToken.Column
					} else {
						// If namespace extends to EOF, use a large line number
						// This ensures the range is always valid (no negative lines)
						endLine = 999999
						endChar = 0
					}
					// Reuse the scope if this namespace was already opened
					// earlier in the file, so both blocks contribute to the
					// same set of symbols (manual 9.3).
					nsScope := currentScope.FindNamespace(stmt.Name.Value)
					if nsScope == nil {
						nsScope = &Scope{
							Name:     stmt.Name.Value,
							Parent:   currentScope,
							Children: make([]*Scope, 0),
							Symbols:  make(map[string]*Symbol),
							Uri:      documentOf(stmt.Token, currentScope),
							Range: Range{
								Start: Position{Line: stmt.Name.Token.Line - 1, Character: stmt.Name.Token.Column - 1},
								End:   Position{Line: endLine, Character: endChar},
							},
						}
						currentScope.AddChildScope(nsScope)
					} else if nsScope.Uri == documentOf(stmt.Token, currentScope) && endLine > nsScope.Range.End.Line {
						nsScope.Range.End = Position{Line: endLine, Character: endChar}
					}
					stmt.Block.Scope = nsScope
					sb.buildScope(stmt.Block.Statements, nsScope)
				} else if directiveName == ".function" || directiveName == ".macro" || directiveName == ".pseudocommand" {
					// The body gets its own scope holding the parameters, so a
					// reference to one resolves and hover can describe it.
					log.Debug("buildScope: Processing block for directive '%s'", stmt.Token.Literal)
					bodyScope := &Scope{
						Name:     stmt.Name.Value,
						IsBody:   true,
						Parent:   currentScope,
						Children: make([]*Scope, 0),
						Symbols:  make(map[string]*Symbol),
						Uri:      documentOf(stmt.Token, currentScope),
						Range: Range{
							Start: Position{Line: stmt.Token.Line - 1, Character: stmt.Token.Column - 1},
							End:   Position{Line: blockEndLine(stmt.Block), Character: 0},
						},
					}
					for _, parameter := range stmt.Parameters {
						if parameter == nil {
							continue
						}
						bodyScope.Symbols[parameter.Value] = &Symbol{
							Name: parameter.Value,
							Kind: Parameter,
							Position: Position{
								Line:      parameter.Token.Line - 1,
								Character: parameter.Token.Column - 1,
							},
							URI:   parameter.Token.File,
							Scope: bodyScope,
						}
					}
					currentScope.AddChildScope(bodyScope)
					stmt.Block.Scope = bodyScope
					sb.buildScope(stmt.Block.Statements, bodyScope)
				} else {
					sb.buildBlockScope(stmt.Block, nil, currentScope)
				}
			}

		case *ExpressionStatement:
			// Check if this is an enum constant assignment (YELLOW = 7)
			if expr, ok := stmt.Expression.(*InfixExpression); ok {
				if expr.Operator == "=" {
					if ident, ok := expr.Left.(*Identifier); ok {
						// This is an assignment like YELLOW = 7 inside .enum
						symbol := &Symbol{
							Name:  ident.Value,
							Kind:  Constant,
							Value: expr.Right.TokenLiteral(),
							Position: Position{
								Line:      ident.Token.Line - 1,
								Character: ident.Token.Column - 1,
							},
							URI:    ident.Token.File,
							Scope:  currentScope,
							Branch: sb.branch,
						}
						if err := currentScope.AddSymbol(symbol); err != nil {
							diagnostic := Diagnostic{
								Severity: SeverityError,
								Range:    Range{Start: symbol.Position, End: Position{Line: symbol.Position.Line, Character: symbol.Position.Character + len(symbol.Name)}},
								Message:  err.Error(),
								Source:   "parser",
								URI:      symbol.URI,
							}
							sb.diagnostics = append(sb.diagnostics, diagnostic)
						}
						log.Debug("buildScope: Added enum constant '%s' = %s", ident.Value, symbol.Value)
					}
				}
			}

		default:
			log.Debug("buildScope: Encountered unknown statement type: %T", statement)
		}
	}
}
