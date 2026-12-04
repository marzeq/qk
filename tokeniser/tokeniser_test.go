package tokeniser

import (
	"strings"
	"testing"
)

func TestLineCommentAtEOF(t *testing.T) {
	for _, source := range []string{
		"module main\nlet main() {} // trailing comment",
		"module main\nlet main() {} //",
	} {
		tokens, err := NewTokeniser(source, "comment.qk").Tokenise()
		if err != nil {
			t.Fatal(err)
		}
		if len(tokens) == 0 || tokens[len(tokens)-1].Type != TokenEof {
			t.Fatalf("expected EOF token, got %v", tokens)
		}
		if got := tokens[len(tokens)-1].Loc.Offset; got != len(source) {
			t.Fatalf("EOF offset = %d, want %d", got, len(source))
		}
	}
}

func TestUnterminatedBlockComment(t *testing.T) {
	for _, source := range []string{
		"/*",
		"module main\nlet main() {} /* unterminated",
		"/* spans\nlines",
	} {
		_, err := NewTokeniser(source, "comment.qk").Tokenise()
		if err == nil || !strings.Contains(err.Error(), "expected '*/' to end block comment") {
			t.Fatalf("expected unterminated block comment error for %q, got %v", source, err)
		}
	}

	tokens, err := NewTokeniser("/* closed */", "comment.qk").Tokenise()
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 1 || tokens[0].Type != TokenEof {
		t.Fatalf("unexpected tokens after closed block comment: %v", tokens)
	}
}

func TestBlockCommentPreservesNewlineTokens(t *testing.T) {
	const source = "/* first\nsecond\n*/"
	tokens, err := NewTokeniser(source, "comment.qk").Tokenise()
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 3 || tokens[0].Type != TokenNewline || tokens[1].Type != TokenNewline || tokens[2].Type != TokenEof {
		t.Fatalf("unexpected block comment tokens: %v", tokens)
	}
	for index, offset := range []int{8, 15} {
		if tokens[index].Loc.Offset != offset || tokens[index].Loc.EndOffset != offset+1 {
			t.Fatalf("newline %d span = %d:%d, want %d:%d", index, tokens[index].Loc.Offset, tokens[index].Loc.EndOffset, offset, offset+1)
		}
	}
}

func TestCharacterLiteralRequiresASCII(t *testing.T) {
	for _, source := range []string{"'é'", "'€'"} {
		_, err := NewTokeniser(source, "char.qk").Tokenise()
		if err == nil || !strings.Contains(err.Error(), "character literal must be ASCII") {
			t.Fatalf("expected ASCII character literal error for %q, got %v", source, err)
		}
	}

	for _, source := range []string{"'A'", "'\\n'", "'\\0'"} {
		tokens, err := NewTokeniser(source, "char.qk").Tokenise()
		if err != nil {
			t.Fatalf("ASCII character literal %q: %v", source, err)
		}
		if len(tokens) != 2 || tokens[0].Type != TokenChar || tokens[1].Type != TokenEof {
			t.Fatalf("unexpected tokens for %q: %v", source, tokens)
		}
	}
}

func TestEscapedApostrophe(t *testing.T) {
	for _, test := range []struct {
		source string
		kind   TokenKind
	}{
		{source: "'\\''", kind: TokenChar},
		{source: "\"\\'\"", kind: TokenString},
	} {
		tokens, err := NewTokeniser(test.source, "apostrophe.qk").Tokenise()
		if err != nil {
			t.Fatalf("tokenising %q: %v", test.source, err)
		}
		if len(tokens) != 2 || tokens[0].Type != test.kind || tokens[0].Value != "'" || tokens[1].Type != TokenEof {
			t.Fatalf("unexpected tokens for %q: %v", test.source, tokens)
		}
	}
}

func TestUnterminatedStringAtEOF(t *testing.T) {
	for _, source := range []string{
		"\"unterminated",
		"c\"unterminated",
		"\"unterminated\n",
		"c\"unterminated\n",
	} {
		_, err := NewTokeniser(source, "string.qk").Tokenise()
		if err == nil || !strings.Contains(err.Error(), "expected '\"' to end a string") {
			t.Fatalf("expected missing closing quote for %q, got %v", source, err)
		}
	}
}

func TestStrayBackslash(t *testing.T) {
	for _, source := range []string{"\\", "\\x", "let x = 1 \\x"} {
		_, err := NewTokeniser(source, "backslash.qk").Tokenise()
		if err == nil || !strings.Contains(err.Error(), "backslash must be followed by a newline") {
			t.Fatalf("expected stray backslash error for %q, got %v", source, err)
		}
	}

	tokens, err := NewTokeniser("\\\nvalue", "backslash.qk").Tokenise()
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 2 || tokens[0].Type != TokenIdentifier || tokens[0].Value != "value" || tokens[1].Type != TokenEof {
		t.Fatalf("unexpected line continuation tokens: %v", tokens)
	}
}
