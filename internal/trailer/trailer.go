// Package trailer carries an attribution note in the message of its commit.
//
// A block is one folded Git trailer. Its payload is gzip and base64 around
// one text record per line:
//
//	w h IDENTITY                     who: a human
//	w a AGENT MODEL SESSION          who: an agent
//	w o IDENTITY AGENT MODEL SESSION who: a human who changed agent lines
//	t TIMESTAMP
//	s AGENT SESSION MODEL FIRST LAST ADDED DELETED ACCEPTED OVERRIDDEN
//	f BLOB LINES PATH RANGE...       a file, with RANGE as START[-END]=WHO[.TIME]
//	x BLOB LINES PATH                a file whose ranges did not fit
//
// WHO, TIME, FIRST, and LAST count the who and time records from 1. Lines of
// a file that no RANGE covers are untracked.
//
// Anyone who can author a commit can write a block, so Blocks bounds what it
// reads and ignores a block with anything wrong in it. What a valid block may
// attribute is for the caller to limit.
package trailer

import (
	"errors"
	"strings"

	"github.com/amichne/attributed/internal/model"
)

const (
	key     = "Attributed:"
	version = "v1"
	// lineColumns is the width the writer folds a block at.
	lineColumns = 72
)

// ErrTooLarge reports a note that does not fit the limit even without any
// ranges.
var ErrTooLarge = errors.New("attribution does not fit in the commit message")

// Block is the attribution that one commit stated in its message.
type Block struct {
	Note model.Note
	// Omitted lists the paths the writer left out of Note for size.
	Omitted []string
}

// unreserved reports whether a token holds character as it is. Every other
// byte is written as %XX, so a token never contains a separator.
func unreserved(character byte) bool {
	switch {
	case 'a' <= character && character <= 'z', 'A' <= character && character <= 'Z',
		'0' <= character && character <= '9':
		return true
	}
	return strings.IndexByte("._/~+@,=:-", character) >= 0
}
