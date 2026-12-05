package syncstate

import (
	"errors"
	"fmt"
	"math"

	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/storage"
)

var ErrNotImplemented = errors.New("TODO W10: conflict ordering not implemented")
var ErrEquivocation = errors.New("same writer and version disagree")

type Versioned struct {
	storage.Metadata
	Version  uint64 `json:"version"`
	WriterID string `json:"writer_id"`
}

// Validate checks one record before it is compared: a portable name, a size
// within the file limit, a lowercase SHA-256, a positive version and a valid
// writer ID.
func (v Versioned) Validate() error {
	if err := storage.ValidateName(v.Name); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if v.Size < 0 || v.Size > config.MaxFileLimit || !storage.ValidSHA256(v.SHA256) {
		return fmt.Errorf("%w: size or digest of %q", ErrInvalid, v.Name)
	}
	if v.Version == 0 || !config.ValidID(v.WriterID) {
		return fmt.Errorf("%w: version or writer of %q", ErrInvalid, v.Name)
	}
	return nil
}

// ErrInvalid reports a malformed record.
var ErrInvalid = errors.New("invalid versioned metadata")

// ErrOverflow reports that the logical counter cannot advance.
var ErrOverflow = errors.New("logical version counter overflow")

// Compare returns -1 if a loses, +1 if a wins, 0 for the same version and
// content. The order is (Version, WriterID), compared lexicographically; the
// wall clock and the content hash are never used to break a tie. The same
// writer and version with a different size or digest is ErrEquivocation.
func Compare(a, b Versioned) (int, error) {
	if err := a.Validate(); err != nil {
		return 0, err
	}
	if err := b.Validate(); err != nil {
		return 0, err
	}
	if a.Name != b.Name {
		return 0, fmt.Errorf("%w: different names %q and %q", ErrInvalid, a.Name, b.Name)
	}
	switch {
	case a.Version > b.Version:
		return 1, nil
	case a.Version < b.Version:
		return -1, nil
	case a.WriterID > b.WriterID:
		return 1, nil
	case a.WriterID < b.WriterID:
		return -1, nil
	}
	if a.Size != b.Size || a.SHA256 != b.SHA256 {
		return 0, fmt.Errorf("%w: %s version %d by %s", ErrEquivocation, a.Name, a.Version, a.WriterID)
	}
	return 0, nil
}

// NextVersion returns the version for a local write: one above every version
// this node has observed. It refuses to wrap around.
func NextVersion(observed uint64) (uint64, error) {
	if observed == math.MaxUint64 {
		return 0, ErrOverflow
	}
	return observed + 1, nil
}
