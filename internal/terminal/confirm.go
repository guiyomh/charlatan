// Package terminal asks the user to confirm destructive operations.
package terminal

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/guiyomh/charlatan/internal/app"
)

// ErrNotConfirmed is returned when the typed name does not match.
var ErrNotConfirmed = errors.New("confirmation did not match: nothing was emptied")

// Confirmer asks to type the database name before tables are emptied.
type Confirmer struct {
	In  io.Reader
	Out io.Writer
	// Interactive tells whether In is a terminal someone can type into.
	Interactive bool
	// AssumeYes approves without asking (--yes).
	AssumeYes bool
	// Target describes the database, without its password.
	Target string
	// Name is what the user must type to confirm.
	Name string
}

// IsTerminal reports whether f is an interactive terminal.
func IsTerminal(f *os.File) bool {
	info, err := f.Stat()

	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// ConfirmTruncate implements app.Confirmer.
func (c *Confirmer) ConfirmTruncate(ctx context.Context, tables []app.TableLoad) error {
	if err := c.describe(tables); err != nil {
		return err
	}
	if c.AssumeYes {
		return nil
	}
	if !c.Interactive {
		return fmt.Errorf("%w: no terminal to ask, pass --yes to empty the tables anyway", app.ErrConfirmationRequired)
	}

	if _, err := fmt.Fprintf(c.Out, "\nType the database name (%s) to empty these tables: ", c.Name); err != nil {
		return fmt.Errorf("ask confirmation: %w", err)
	}
	answer, err := readLine(ctx, c.In)
	if err != nil {
		return err
	}
	if strings.TrimSpace(answer) != c.Name {
		return ErrNotConfirmed
	}

	return nil
}

func (c *Confirmer) describe(tables []app.TableLoad) error {
	tw := tabwriter.NewWriter(c.Out, 0, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "--truncate will empty these tables of %s:\n\n", c.Target)
	fmt.Fprintln(tw, "  TABLE\tROWS")
	for _, t := range tables {
		fmt.Fprintf(tw, "  %s\t%d\n", t.Name, t.Rows)
	}
	if err := tw.Flush(); err != nil {
		return fmt.Errorf("describe truncate: %w", err)
	}

	return nil
}

// readLine reads one line, giving up when ctx is canceled (Ctrl+C).
func readLine(ctx context.Context, in io.Reader) (string, error) {
	type result struct {
		line string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		line, err := bufio.NewReader(in).ReadString('\n')
		if errors.Is(err, io.EOF) && line != "" {
			err = nil
		}
		done <- result{line, err}
	}()

	select {
	case <-ctx.Done():
		return "", fmt.Errorf("confirmation: %w", context.Cause(ctx))
	case r := <-done:
		if r.err != nil {
			return "", fmt.Errorf("read confirmation: %w", r.err)
		}

		return r.line, nil
	}
}
