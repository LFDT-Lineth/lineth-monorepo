package predecoding

import (
	"fmt"
	"io"

	"github.com/LFDT-Lineth/zkc/pkg/util/collection/bit"
)

// This file holds what the other files of the package share: the options and
// the bit-array helper.

type config struct {
	maxDecodedRecords uint64
	// maxDecodedRecordsSet is true when WithMaxDecodedRecords was given. Zero
	// is a valid cap, so the value alone cannot tell.
	maxDecodedRecordsSet bool
	includeExecutable    bool
	sectionsWriter       io.Writer
}

// Option configures predecoding.
type Option func(*config) error

// WithMaxDecodedRecords limits the aligned executable span decoded by
// [Predecode] and [PrepareInputs]. A zero limit rejects every non-empty
// executable program.
func WithMaxDecodedRecords(maximum uint64) Option {
	return func(cfg *config) error {
		cfg.maxDecodedRecords = maximum
		cfg.maxDecodedRecordsSet = true
		return nil
	}
}

// WithIncludeExecutable includes the executable-blob bitmap used by the
// standalone predecoding proof in the map returned by [PrepareInputs].
func WithIncludeExecutable() Option {
	return func(cfg *config) error {
		cfg.includeExecutable = true
		return nil
	}
}

// WithSectionsWriter writes the legacy diagnostic blob table while
// [PrepareInputs] encodes the ELF mapping.
func WithSectionsWriter(writer io.Writer) Option {
	return func(cfg *config) error {
		if writer == nil {
			return fmt.Errorf("sections writer is nil")
		}
		cfg.sectionsWriter = writer
		return nil
	}
}

func applyOptions(options []Option) (config, error) {
	cfg := config{maxDecodedRecords: DefaultMaxDecodedRecords}
	for _, option := range options {
		if option == nil {
			return config{}, fmt.Errorf("applying predecoding option: nil option")
		}
		if err := option(&cfg); err != nil {
			return config{}, fmt.Errorf("applying predecoding option: %w", err)
		}
	}
	return cfg, nil
}

// BitArrayFromBytes constructs a bit array directly from a slice of zero or
// more bytes, such that every bit of every byte is included in the final array.
func BitArrayFromBytes(bytes ...byte) bit.Array {
	return bit.NewArray(bytes, uint(len(bytes)*8), bit.BigEndian)
}
