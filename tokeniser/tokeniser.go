package tokeniser

import (
	"math/big"
	"strings"

	"github.com/marzeq/qk/shared"
)

type Tokeniser struct {
	pos        int
	line       int
	col        int
	text       []rune
	sourceText string
	fileOrigin string
	tokens     []Token
}

func NewTokeniser(text, origin string) *Tokeniser {
	return &Tokeniser{pos: 0, line: 1, col: 1, fileOrigin: origin, text: []rune(text), sourceText: text}
}

func (t *Tokeniser) Peek() rune {
	if t.pos >= len(t.text) || t.pos < 0 {
		return 0
	}

	return t.text[t.pos]
}

func (t *Tokeniser) Next() rune {
	pos := t.pos + 1

	if pos >= len(t.text) || pos < 0 {
		return 0
	}

	return t.text[pos]
}

func (t *Tokeniser) Inc() *Tokeniser {
	if t.Peek() == '\n' {
		t.line++
		t.col = 1
	} else if t.Peek() != '\r' {
		t.col++
	}

	t.pos++

	return t
}

func (t *Tokeniser) Consume() rune {
	c := t.Peek()
	t.Inc()

	return c
}

func IsAlpha(c rune) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func IsNum(c rune) bool {
	return (c >= '0' && c <= '9')
}

func IsLegalWordStart(c rune) bool {
	return IsAlpha(c) || c == '_'
}

func IsLegalWordChar(c rune) bool {
	return IsLegalWordStart(c) || IsNum(c)
}

func IsSpace(c rune) bool {
	return c == ' ' || c == '\t' || c == '\r'
}

func (t *Tokeniser) ReadWord() string {
	var s strings.Builder

	for IsLegalWordChar(t.Peek()) {
		s.WriteString(string(t.Consume()))
	}

	return s.String()
}

func (t *Tokeniser) ReadNumber() (string, int, error) {
	negative := false

	if t.Peek() == '-' {
		t.Inc()
		negative = true
	}

	base := 10
	prefixed := false
	if t.Peek() == '0' {
		switch t.Next() {
		case 'b', 'B':
			base, prefixed = 2, true
		case 'o', 'O':
			base, prefixed = 8, true
		case 'x', 'X':
			base, prefixed = 16, true
		}
		if prefixed {
			t.Inc().Inc()
		}
	}

	var digits strings.Builder
	for !IsSpace(t.Peek()) && t.Peek() != '\n' {
		c := t.Peek()
		if !IsAlpha(c) && !IsNum(c) {
			break
		}
		if digitValue(c) >= base {
			return "", 0, shared.NewError(t.GetLoc(), "invalid digit %q for base-%d integer literal", c, base)
		}
		digits.WriteRune(t.Consume())
	}

	if digits.Len() == 0 {
		return "", 0, shared.NewError(t.GetLoc(), "expected digits in base-%d integer literal", base)
	}
	if prefixed && t.Peek() == '.' && IsNum(t.Next()) {
		return "", 0, shared.NewError(t.GetLoc(), "base-%d floating-point literals are not supported", base)
	}
	if !prefixed && t.Peek() == '.' && IsNum(t.Next()) {
		digits.WriteRune(t.Consume())
		for IsNum(t.Peek()) {
			digits.WriteRune(t.Consume())
		}
		if IsAlpha(t.Peek()) {
			return "", 0, shared.NewError(t.GetLoc(), "invalid character %q in floating-point literal", t.Peek())
		}
	}

	value := digits.String()
	if prefixed {
		integer, ok := new(big.Int).SetString(value, base)
		if !ok {
			return "", 0, shared.NewError(t.GetLoc(), "invalid base-%d integer literal", base)
		}
		value = integer.String()
	}
	if negative {
		value = "-" + value
	}
	return value, base, nil
}

func digitValue(c rune) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	default:
		return 36
	}
}

func (t *Tokeniser) HanldeEscape() (string, error) {
	c := t.Consume()
	if c != '\\' {
		return string(c), nil
	} else {
		switch t.Consume() {
		case '\\':
			return "\\", nil
		case '"':
			return "\"", nil
		case '\'':
			return "'", nil
		case 'n':
			return "\n", nil
		case 'r':
			return "\r", nil
		case 't':
			return "\t", nil
		case 'b':
			return "\b", nil
		case 'f':
			return "\f", nil
		case 'v':
			return "\v", nil
		case 'a':
			return "\a", nil
		case '0':
			return string(rune(0)), nil
		default:
			return "", shared.NewError(t.GetLoc(), "invalid escape sequence")
		}
	}
}

func (t *Tokeniser) ReadString() (string, error) {
	var s strings.Builder

	if t.Peek() != '"' {
		return "", shared.NewError(t.GetLoc(), "expected '\"' to start a string")
	}
	t.Inc()

	for t.Peek() != '"' && t.Peek() != '\n' && t.Peek() != 0 {
		ch, err := t.HanldeEscape()
		if err != nil {
			return "", err
		}
		s.WriteString(ch)
	}

	if t.Peek() != '"' {
		return "", shared.NewError(t.GetLoc(), "expected '\"' to end a string")
	}
	t.Inc()

	return s.String(), nil
}

func (t *Tokeniser) IgnoreComment() {
	t.Inc().Inc()

	for t.Peek() != '\n' && t.Peek() != 0 {
		t.Inc()
	}
}

func (t *Tokeniser) IgnoreMultilineComment() error {
	start := t.GetLoc()
	t.Inc().Inc()

	for {
		if t.Peek() == '*' && t.Next() == '/' {
			t.Inc().Inc()
			return nil
		}
		if t.Peek() == 0 {
			end := t.GetLoc()
			start.EndLC, start.EndOffset = end.LC, end.Offset
			return shared.NewError(start, "expected '*/' to end block comment")
		}
		if t.Peek() == '\n' {
			t.AddToken(TokenNewline, t.GetLoc())
		}
		t.Inc()
	}
}

func (t *Tokeniser) GetLoc() shared.Location {
	lc := shared.LineCol{Line: t.line, Col: t.col}
	return shared.Location{
		FilePath:   t.fileOrigin,
		SourceText: t.sourceText,
		LC:         lc,
		EndLC:      lc,
		Offset:     t.pos,
		EndOffset:  t.pos,
	}
}

func (t *Tokeniser) AddToken(ttype TokenKind, loc shared.Location, _value ...string) {
	value := ""
	if len(_value) > 0 {
		value = _value[0]
	}

	end := t.GetLoc()
	if end.Offset == loc.Offset && ttype != TokenEof {
		width := tokenWidth(ttype)
		end = loc
		for i := 0; i < width && end.EndOffset < len(t.text); i++ {
			c := t.text[end.EndOffset]
			end.EndOffset++
			if c == '\n' {
				end.EndLC.Line++
				end.EndLC.Col = 1
			} else if c != '\r' {
				end.EndLC.Col++
			}
		}
	} else {
		loc.EndLC = end.LC
		loc.EndOffset = end.Offset
		end = loc
	}
	loc.EndLC = end.EndLC
	loc.EndOffset = end.EndOffset
	t.tokens = append(t.tokens, Token{Type: ttype, Value: value, Loc: loc})
}

func (t *Tokeniser) previousTokenEndsExpressionHere() bool {
	if len(t.tokens) == 0 {
		return false
	}

	previous := t.tokens[len(t.tokens)-1]
	if previous.Loc.EndOffset != t.pos {
		return false
	}

	switch previous.Type {
	case TokenIdentifier, TokenNumber, TokenFloat, TokenString, TokenCString, TokenChar,
		TokenCloseParen, TokenCloseCurly, TokenCloseSquare:
		return true
	case TokenKeyword:
		return previous.Value == string(KeywordTrue) ||
			previous.Value == string(KeywordFalse) ||
			previous.Value == string(KeywordNil)
	default:
		return false
	}
}

func (t *Tokeniser) previousTokenIsHere(ttype TokenKind) bool {
	if len(t.tokens) == 0 {
		return false
	}
	previous := t.tokens[len(t.tokens)-1]
	return previous.Type == ttype && previous.Loc.EndOffset == t.pos
}

func tokenWidth(kind TokenKind) int {
	switch kind {
	case TokenNoInitializer, TokenShiftLeftBy, TokenShiftRightBy, Token3Dots:
		return 3
	case TokenEqualsEquals, TokenNotEquals, TokenLessEquals, TokenGreaterEquals,
		TokenShiftLeft, TokenShiftRight, TokenIncBy, TokenDecBy, TokenMulBy,
		TokenDivBy, TokenModBy, TokenBitwiseAndBy, TokenBitwiseOrBy,
		TokenBitwiseXorBy, TokenLogicalAnd, TokenLogicalOr, Token2Dots,
		TokenArrow, TokenFatArrow:
		return 2
	default:
		return 1
	}
}

var keywords = map[string]struct{}{
	string(KeywordLet):      {},
	string(KeywordMut):      {},
	string(KeywordStruct):   {},
	string(KeywordEnum):     {},
	string(KeywordUnion):    {},
	string(KeywordOpaque):   {},
	string(KeywordTrait):    {},
	string(KeywordDyn):      {},
	string(KeywordType):     {},
	string(KeywordAlias):    {},
	string(KeywordIf):       {},
	string(KeywordMatch):    {},
	string(KeywordAs):       {},
	string(KeywordElse):     {},
	string(KeywordFor):      {},
	string(KeywordBreak):    {},
	string(KeywordContinue): {},
	string(KeywordReturn):   {},
	string(KeywordDefer):    {},
	string(KeywordImport):   {},
	string(KeywordModule):   {},
	string(KeywordPub):      {},
	string(KeywordTrue):     {},
	string(KeywordFalse):    {},
	string(KeywordNil):      {},
	string(KeywordIn):       {},
}

func IsKeyword(w string) bool {
	_, ok := keywords[w]
	return ok
}

func (t *Tokeniser) Tokenise() ([]Token, error) {
	for {
		c := t.Peek()

		if c == 0 {
			t.AddToken(TokenEof, t.GetLoc())
			return t.tokens, nil
		}

		if IsSpace(c) {
			t.Inc()
			continue
		}

		if c == 'c' && t.Next() == '"' {
			pos := t.GetLoc()
			t.Inc()
			s, err := t.ReadString()
			if err != nil {
				return nil, err
			}
			t.AddToken(TokenCString, pos, s)
			continue
		}

		if IsLegalWordStart(c) {
			pos := t.GetLoc()
			w := t.ReadWord()

			if IsKeyword(w) {
				t.AddToken(TokenKeyword, pos, w)
			} else {
				t.AddToken(TokenIdentifier, pos, w)
			}
			continue
		}

		if IsNum(c) {
			pos := t.GetLoc()
			n, base, err := t.ReadNumber()
			if err != nil {
				return nil, err
			}

			kind := TokenNumber
			if strings.ContainsRune(n, '.') {
				kind = TokenFloat
			}
			t.AddToken(kind, pos, n)
			t.tokens[len(t.tokens)-1].NumberBase = base
			continue
		}

		switch c {
		case '"':
			pos := t.GetLoc()
			s, err := t.ReadString()
			if err != nil {
				return nil, err
			}

			t.AddToken(TokenString, pos, s)
			continue
		case '\\':
			if t.Next() == '\n' {
				t.Inc().Inc()
				continue
			}
			return nil, shared.NewError(t.GetLoc(), "backslash must be followed by a newline")
		case '\n':
			t.AddToken(TokenNewline, t.GetLoc())
			t.Inc()
			continue
		case '(':
			t.AddToken(TokenOpenParen, t.GetLoc())
			t.Inc()
			continue
		case ')':
			t.AddToken(TokenCloseParen, t.GetLoc())
			t.Inc()
			continue
		case '{':
			t.AddToken(TokenOpenCurly, t.GetLoc())
			t.Inc()
			continue
		case '}':
			t.AddToken(TokenCloseCurly, t.GetLoc())
			t.Inc()
			continue
		case '[':
			t.AddToken(TokenOpenSquare, t.GetLoc())
			t.Inc()
			continue
		case ']':
			t.AddToken(TokenCloseSquare, t.GetLoc())
			t.Inc()
			continue
		case '=':
			if t.Next() == '>' {
				t.AddToken(TokenFatArrow, t.GetLoc())
				t.Inc().Inc()
			} else if t.Next() == '=' {
				t.AddToken(TokenEqualsEquals, t.GetLoc())
				t.Inc().Inc()
			} else {
				t.AddToken(TokenEquals, t.GetLoc())
				t.Inc()
			}
			continue
		case '!':
			if t.Next() == '=' {
				t.AddToken(TokenNotEquals, t.GetLoc())
				t.Inc().Inc()
			} else {
				t.AddToken(TokenExclam, t.GetLoc())
				t.Inc()
			}
			continue
		case '<':
			if t.Next() == '<' && t.pos+2 < len(t.text) && t.text[t.pos+2] == '=' {
				t.AddToken(TokenShiftLeftBy, t.GetLoc())
				t.Inc().Inc().Inc()
			} else if t.Next() == '<' {
				t.AddToken(TokenShiftLeft, t.GetLoc())
				t.Inc().Inc()
			} else if t.Next() == '=' {
				t.AddToken(TokenLessEquals, t.GetLoc())
				t.Inc().Inc()
			} else {
				t.AddToken(TokenLess, t.GetLoc())
				t.Inc()
			}
			continue
		case '>':
			if t.Next() == '>' && t.pos+2 < len(t.text) && t.text[t.pos+2] == '=' {
				t.AddToken(TokenShiftRightBy, t.GetLoc())
				t.Inc().Inc().Inc()
			} else if t.Next() == '>' {
				t.AddToken(TokenShiftRight, t.GetLoc())
				t.Inc().Inc()
			} else if t.Next() == '=' {
				t.AddToken(TokenGreaterEquals, t.GetLoc())
				t.Inc().Inc()
			} else {
				t.AddToken(TokenGreater, t.GetLoc())
				t.Inc()
			}
			continue
		case '+':
			if t.Next() == '=' {
				t.AddToken(TokenIncBy, t.GetLoc())
				t.Inc().Inc()
			} else {
				t.AddToken(TokenPlus, t.GetLoc())
				t.Inc()
			}
			continue
		case '-':
			if t.Next() == '-' && t.pos+2 < len(t.text) && t.text[t.pos+2] == '-' {
				t.AddToken(TokenNoInitializer, t.GetLoc())
				t.Inc().Inc().Inc()
			} else if IsNum(t.Next()) &&
				!t.previousTokenEndsExpressionHere() &&
				!t.previousTokenIsHere(TokenMinus) {
				pos := t.GetLoc()
				n, base, err := t.ReadNumber()
				if err != nil {
					return nil, err
				}

				kind := TokenNumber
				if strings.ContainsRune(n, '.') {
					kind = TokenFloat
				}
				t.AddToken(kind, pos, n)
				t.tokens[len(t.tokens)-1].NumberBase = base
			} else if t.Next() == '=' {
				t.AddToken(TokenDecBy, t.GetLoc())
				t.Inc().Inc()
			} else if t.Next() == '>' {
				t.AddToken(TokenArrow, t.GetLoc())
				t.Inc().Inc()
			} else {
				t.AddToken(TokenMinus, t.GetLoc())
				t.Inc()
			}
			continue
		case '*':
			if t.Next() == '=' {
				t.AddToken(TokenMulBy, t.GetLoc())
				t.Inc().Inc()
			} else {
				t.AddToken(TokenAsterisk, t.GetLoc())
				t.Inc()
			}
			continue
		case '/':
			if t.Next() == '/' {
				t.IgnoreComment()
			} else if t.Next() == '*' {
				if err := t.IgnoreMultilineComment(); err != nil {
					return nil, err
				}
			} else if t.Next() == '=' {
				t.AddToken(TokenDivBy, t.GetLoc())
				t.Inc().Inc()
			} else {
				t.AddToken(TokenSlash, t.GetLoc())
				t.Inc()
			}
			continue
		case '%':
			if t.Next() == '=' {
				t.AddToken(TokenModBy, t.GetLoc())
				t.Inc().Inc()
			} else {
				t.AddToken(TokenPercent, t.GetLoc())
				t.Inc()
			}
			continue
		case '&':
			if t.Next() == '=' {
				t.AddToken(TokenBitwiseAndBy, t.GetLoc())
				t.Inc().Inc()
			} else if t.Next() == '&' {
				t.AddToken(TokenLogicalAnd, t.GetLoc())
				t.Inc().Inc()
			} else {
				t.AddToken(TokenAmpersand, t.GetLoc())
				t.Inc()
			}
			continue
		case '|':
			if t.Next() == '=' {
				t.AddToken(TokenBitwiseOrBy, t.GetLoc())
				t.Inc().Inc()
			} else if t.Next() == '|' {
				t.AddToken(TokenLogicalOr, t.GetLoc())
				t.Inc().Inc()
			} else {
				t.AddToken(TokenPipe, t.GetLoc())
				t.Inc()
			}
			continue
		case '^':
			if t.Next() == '=' {
				t.AddToken(TokenBitwiseXorBy, t.GetLoc())
				t.Inc().Inc()
			} else {
				t.AddToken(TokenCaret, t.GetLoc())
				t.Inc()
			}
			continue
		case '~':
			t.AddToken(TokenTilde, t.GetLoc())
			t.Inc()
			continue
		case ';':
			t.AddToken(TokenSemicolon, t.GetLoc())
			t.Inc()
			continue
		case ',':
			t.AddToken(TokenComma, t.GetLoc())
			t.Inc()
			continue
		case ':':
			t.AddToken(TokenColon, t.GetLoc())
			t.Inc()
			continue
		case '@':
			t.AddToken(TokenAt, t.GetLoc())
			t.Inc()
			continue
		case '$':
			t.AddToken(TokenDollar, t.GetLoc())
			t.Inc()
			continue
		case '.':
			loc := t.GetLoc()
			if t.Next() == '.' {
				t.Inc()
				if t.Next() == '.' {
					t.Inc().Inc()
					t.AddToken(Token3Dots, loc)
					continue
				}
				t.Inc()
				t.AddToken(Token2Dots, loc)
				continue
			}

			t.AddToken(TokenDot, t.GetLoc())
			t.Inc()
			continue
		case '\'':
			loc := t.GetLoc()
			t.Inc()
			ch, err := t.HanldeEscape()
			if err != nil {
				return nil, err
			}
			if t.Consume() != '\'' {
				return nil, shared.NewError(loc, "expected ' to end character literal")
			}
			if len(ch) != 1 || ch[0] > 0x7f {
				end := t.GetLoc()
				loc.EndLC, loc.EndOffset = end.LC, end.Offset
				return nil, shared.NewError(loc, "character literal must be ASCII")
			}
			t.AddToken(TokenChar, loc, ch)
			continue
		}

		return nil, shared.NewError(t.GetLoc(), "unexpected character: %c", c)
	}
}
