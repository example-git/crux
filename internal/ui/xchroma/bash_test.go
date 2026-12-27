package xchroma

import (
	"testing"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/stretchr/testify/require"
)

func TestBashHeredocAndBitShift(t *testing.T) {
	t.Parallel()
	lexer := lexers.Get("bash")
	require.NotNil(t, lexer)

	// Delimiter substring inside a word must NOT prematurely close the heredoc.
	src := "cat <<EOF\nEOFINWORD\nEOF\necho done\n"
	it, err := lexer.Tokenise(nil, src)
	require.NoError(t, err)
	tokens := it.Tokens()

	foundEchoBuiltin := false
	for _, tok := range tokens {
		if tok.Value == "EOFINWORD" {
			require.Equal(t, chroma.LiteralString, tok.Type, "body line containing delimiter prefix must stay inside heredoc")
		}
		if tok.Value == "echo" && tok.Type == chroma.NameBuiltin {
			foundEchoBuiltin = true
		}
	}
	require.True(t, foundEchoBuiltin, "expected echo after heredoc to lex as builtin")

	// Arithmetic bit-shift ((1 << n)) must lex << as Operator, not heredoc.
	shiftSrc := "x=$((1 << 4))\necho $x\n"
	it, err = lexer.Tokenise(nil, shiftSrc)
	require.NoError(t, err)
	sawShiftOp := false
	sawEcho := false
	for _, tok := range it.Tokens() {
		if tok.Value == "<<" && tok.Type == chroma.Operator {
			sawShiftOp = true
		}
		if tok.Value == "echo" && tok.Type == chroma.NameBuiltin {
			sawEcho = true
		}
	}
	require.True(t, sawShiftOp, "expected << inside $((...)) to lex as Operator")
	require.True(t, sawEcho, "expected echo after bit-shift to lex as builtin")
}
