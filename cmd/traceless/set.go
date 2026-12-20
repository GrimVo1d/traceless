package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"traceless/internal/core"
	"traceless/internal/format"
	"traceless/internal/format/edit"
)

func runSet(ctx context.Context, args []string, input io.Reader) int {
	fs := newFlagSet("set")
	out := fs.String("o", "", "")
	clearEmpty := fs.Bool("clear-empty", false, "")
	for _, k := range []string{"author", "title", "description", "subject", "keywords", "comment"} {
		fs.String(k, "", "")
	}
	if err := fs.Parse(args); err != nil || fs.NArg() == 0 {
		return usageError(err)
	}
	if *out != "" && fs.NArg() != 1 {
		return usageError(errors.New("-o needs one input file"))
	}
	specified := edit.Changes{}
	fs.Visit(func(f *flag.Flag) {
		if f.Name != "o" && f.Name != "clear-empty" {
			specified[f.Name] = f.Value.String()
		}
	})
	scanner := bufio.NewScanner(input)
	code := exitOK
	for _, path := range fs.Args() {
		if ctx.Err() != nil {
			return exitInterrupted
		}
		var options core.FileOptions
		values := specified
		if len(specified) == 0 {
			h, _, err := options.InspectForDecision(ctx, format.DefaultLimits, path)
			if err != nil {
				code = fail(path, err)
				continue
			}
			values = edit.Changes{}
			action := "keep"
			if *clearEmpty {
				action = "delete"
			}
			fmt.Fprintf(os.Stderr, "%s (%s): Enter to %s the field. Other metadata stays.\n", safe(path), h.Name(), action)
			for _, key := range edit.Fields(h.Name()) {
				fmt.Fprintf(os.Stderr, "%s: ", key)
				if !scanner.Scan() {
					if err := scanner.Err(); err != nil {
						return fail(path, err)
					}
					return fail(path, errors.New("input ended before all fields were answered"))
				}
				values[key] = scanner.Text()
			}
		}
		changes := edit.Changes{}
		for k, v := range values {
			if v != "" || *clearEmpty {
				changes[k] = v
			}
		}
		if len(changes) == 0 {
			fmt.Printf("%s: no changes, no copy written\n", safe(path))
			continue
		}
		dst := *out
		if dst == "" {
			ext := filepath.Ext(path)
			dst = strings.TrimSuffix(path, ext) + ".set" + ext
		}
		h, err := options.SetFile(ctx, format.DefaultLimits, path, dst, changes)
		if err != nil {
			code = fail(path, err)
			continue
		}
		fmt.Printf("%s -> %s (%s, metadata edited, other metadata retained)\n", safe(path), safe(dst), h.Name())
	}
	return code
}
