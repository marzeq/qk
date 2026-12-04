package tokeniser

import "testing"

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
