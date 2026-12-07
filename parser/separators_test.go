package parser

import (
	"strings"
	"testing"

	"github.com/marzeq/qk/tokeniser"
)

func TestAggregateEntrySeparators(t *testing.T) {
	cases := []struct {
		name, source string
		valid        bool
	}{
		{"struct newline", "let T = struct { a: i32\n b: i32 }", true},
		{"struct comma", "let T = struct { a: i32,\n b: i32, }", true},
		{"struct mixed", "let T = struct { a: i32,\n b: i32\n c: i32 }", false},
		{"enum newline", "let T = enum { A\n B }", true},
		{"enum mixed", "let T = enum { A,\n B\n C }", false},
		{"flags newline", "let T = flags(u8) { A\n B }", true},
		{"flags mixed", "let T = flags(u8) { A,\n B\n C }", false},
		{"union newline", "let T = union { a: i32\n b: str }", true},
		{"union mixed", "let T = union { a: i32,\n b: str\n c: bool }", false},
		{"tagged union newline", "let T = union(@auto) { A\n B(i32) }", true},
		{"record literal newline", "let x = .{ a = 1\n b = 2 }", true},
		{"record literal mixed", "let x = .{ a = 1,\n b = 2\n c = 3 }", false},
		{"flags literal newline", "let x = T.{ .A\n .B }", true},
		{"flags literal mixed", "let x = T.{ .A,\n .B\n .C }", false},
		{"slice empty", "let main() { let x = [] }", true},
		{"slice comma", "let main() { let x = [1,\n 2,\n 3] }", true},
		{"slice trailing comma", "let main() { let x = [1,\n 2,\n] }", true},
		{"slice repeated", "let main() { let x = [1; 3] }", true},
		{"slice newline", "let main() { let x = [1\n 2] }", false},
		{"slice mixed", "let main() { let x = [1,\n 2\n 3] }", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tokens, err := tokeniser.NewTokeniser(tc.source, "test.qk").Tokenise()
			if err != nil {
				t.Fatal(err)
			}
			_, err = NewParser(tokens).Parse()
			if (err == nil) != tc.valid {
				t.Fatalf("parse error = %v, want valid = %v", err, tc.valid)
			}
		})
	}
}

func TestLeadingDotNeedsLineContinuation(t *testing.T) {
	for _, test := range []struct {
		name, source string
		wantError    bool
	}{
		{"missing continuation", "let main() {\n  let value = get()\n    .orient(1)\n}", true},
		{"explicit continuation", "let main() {\n  let value = get() \\\n    .orient(1)\n}", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			tokens, err := tokeniser.NewTokeniser(test.source, "continuation.qk").Tokenise()
			if err != nil {
				t.Fatal(err)
			}
			_, err = NewParser(tokens).Parse()
			if test.wantError {
				if err == nil || !strings.Contains(err.Error(), "use '\\' to continue the previous line") {
					t.Fatalf("expected line continuation error, got %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestBlockCommentNewlineSeparatesStatements(t *testing.T) {
	for _, test := range []struct {
		source string
		valid  bool
	}{
		{source: "let a: i32 = 1 /*\n*/ let b: i32 = 2", valid: true},
		{source: "let a: i32 = 1 /* comment */ let b: i32 = 2", valid: false},
	} {
		tokens, err := tokeniser.NewTokeniser(test.source, "comment.qk").Tokenise()
		if err != nil {
			t.Fatal(err)
		}
		_, err = NewParser(tokens).Parse()
		if (err == nil) != test.valid {
			t.Fatalf("parse error = %v for %q, want valid = %v", err, test.source, test.valid)
		}
	}
}
