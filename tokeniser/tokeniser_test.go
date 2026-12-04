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
