package service

import (
	"testing"

	"github.com/oekit/pkg/errors"
)

func TestClassifyMigrationErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want ErrorClass
	}{
		{"migration not found", ErrMigrationNotFound, ErrorClassNotFound},
		{"migration metadata unsupported", ErrMigrationMetadataUnsupported, ErrorClassValidation},
		{"migration invalid", migrationInvalid("bad %d", 1), ErrorClassValidation},
		{"migration conflict", ErrMigrationConflict, ErrorClassConflict},
		{"wrapped migration invalid", errors.Wrap(migrationInvalid("wrapped"), "ctx"), ErrorClassValidation},
		{"plain", errors.New("plain"), ErrorClassInternal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Classify(tc.err); got != tc.want {
				t.Fatalf("Classify(%v) = %q, want %q", tc.err, got, tc.want)
			}
		})
	}

	if got := migrationInvalid("bad %d", 1).Error(); got != "bad 1" {
		t.Fatalf("migrationInvalid Error() = %q, want %q", got, "bad 1")
	}
	if got := Classify(errors.Wrap(ErrMigrationNotFound, "ctx")); got != ErrorClassNotFound {
		t.Fatalf("wrapped ErrMigrationNotFound = %q, want %q", got, ErrorClassNotFound)
	}
}
