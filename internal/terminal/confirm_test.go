package terminal_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/guiyomh/charlatan/internal/app"
	"github.com/guiyomh/charlatan/internal/terminal"
)

func TestConfirmTruncate(t *testing.T) {
	t.Parallel()
	tables := []app.TableLoad{{Name: "customer", Rows: 21}, {Name: "order", Rows: 50}}

	tests := []struct {
		name        string
		input       string
		interactive bool
		yes         bool
		wantErr     error
	}{
		{name: "typed name", input: "shop\n", interactive: true},
		{name: "typed name with spaces, no newline", input: "  shop ", interactive: true},
		{name: "wrong name", input: "shop2\n", interactive: true, wantErr: terminal.ErrNotConfirmed},
		{name: "empty answer", input: "\n", interactive: true, wantErr: terminal.ErrNotConfirmed},
		{name: "no terminal", wantErr: app.ErrConfirmationRequired},
		{name: "no terminal with --yes", yes: true},
		{name: "--yes does not read", input: "nope\n", interactive: true, yes: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			c := &terminal.Confirmer{
				In: strings.NewReader(tt.input), Out: &out,
				Interactive: tt.interactive, AssumeYes: tt.yes,
				Target: "postgres://app@localhost:5432/shop", Name: "shop",
			}
			err := c.ConfirmTruncate(t.Context(), tables)
			if !errors.Is(err, tt.wantErr) || (tt.wantErr == nil && err != nil) {
				t.Fatalf("error = %v, want %v", err, tt.wantErr)
			}
			for _, want := range []string{"postgres://app@localhost:5432/shop", "customer", "21", "order", "50"} {
				if !strings.Contains(out.String(), want) {
					t.Errorf("output misses %q:\n%s", want, out.String())
				}
			}
		})
	}
}
