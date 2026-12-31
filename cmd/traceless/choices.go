package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"traceless/internal/core"
	"traceless/internal/format"
	"traceless/internal/format/office"
)

func choiceFlag(value, flag, action string) (office.Decision, error) {
	switch value {
	case "":
		return office.Ask, nil
	case action:
		return office.Remove, nil
	case "keep":
		return office.Keep, nil
	default:
		return office.Ask, fmt.Errorf("-%s accepts %s or keep", flag, action)
	}
}

func needsDecision(err error) bool {
	return errors.Is(err, office.ErrLinksDecision) || errors.Is(err, office.ErrNotesDecision) || errors.Is(err, office.ErrHiddenDecision) || errors.Is(err, office.ErrRevisionDecision) || errors.Is(err, office.ErrCommentDecision)
}

// chooseContent binds each requested choice to one inspected file.
func chooseContent(ctx context.Context, path string, flags office.Handler, input *bufio.Reader) (core.FileOptions, string, error) {
	var options core.FileOptions
	h, fields, err := options.InspectForDecision(ctx, format.DefaultLimits, path)
	if err != nil {
		return options, "", err
	}
	switch h.(type) {
	case office.Handler, office.Presentation, office.Spreadsheet:
	default:
		return options, "", errors.New("choices require a supported top-level Office document")
	}
	var kept []string
	found := false
	for _, field := range fields {
		var decision office.Decision
		var flag, action, question string
		var target *office.Decision
		switch field.Name {
		case office.NotesField:
			decision, target, flag, action, question = flags.Notes, &options.DOCX.Notes, "notes", "delete", "Should traceless delete the speaker notes?"
		case office.CommentField:
			decision, target, flag, action, question = flags.Comments, &options.DOCX.Comments, "comments", "delete", "Should traceless delete the comments?"
		case office.HiddenCellsField:
			decision, target, flag, action, question = flags.Hidden, &options.DOCX.Hidden, "hidden", "delete", "Delete hidden sheets and clear hidden rows and columns? Formula results may change."
		case office.LinksField:
			decision, target, flag, action, question = flags.Links, &options.DOCX.Links, "links", "delete", "Should traceless delete spreadsheet hyperlinks?"
		case office.HiddenSlideField:
			decision, target, flag, action, question = flags.Hidden, &options.DOCX.Hidden, "hidden", "delete", "Should traceless delete the hidden slides?"
		case office.HiddenField:
			decision, target, flag, action, question = flags.Hidden, &options.DOCX.Hidden, "hidden", "delete", "Should traceless delete the hidden text?"
		case office.RevisionField:
			decision, target, flag, action, question = flags.Revisions, &options.DOCX.Revisions, "revisions", "accept", "Should traceless accept the tracked changes?"
		default:
			continue
		}
		found = true
		if decision == office.Ask {
			info, err := os.Stdin.Stat()
			if err != nil {
				return options, "", err
			}
			if info.Mode()&os.ModeCharDevice == 0 {
				return options, "", fmt.Errorf("%s requires -%s %s or -%s keep with noninteractive input", field.Name, flag, action, flag)
			}
			decision, err = promptChoice(input, os.Stderr, path, question)
			if err != nil {
				return options, "", err
			}
		}
		*target = decision
		if decision == office.Keep {
			kept = append(kept, strings.ToLower(field.Name))
		}
	}
	if !found {
		return options, "", errors.New("document changed before the cleanup choice")
	}
	if len(kept) == 0 {
		return options, "", nil
	}
	return options, "partial: " + strings.Join(kept, " and ") + " retained", nil
}

func promptChoice(input *bufio.Reader, output io.Writer, path, question string) (office.Decision, error) {
	for {
		if _, err := fmt.Fprintf(output, "%s: %s [yes/no] ", safe(path), question); err != nil {
			return office.Ask, err
		}
		line, err := input.ReadSlice('\n')
		if err != nil {
			return office.Ask, errors.New("no complete answer for cleanup choice")
		}
		switch strings.ToLower(strings.TrimSpace(string(line))) {
		case "y", "yes":
			return office.Remove, nil
		case "n", "no":
			return office.Keep, nil
		}
	}
}

type choiceFlags struct{ notes, comments, revisions, hidden, links *string }

func registerChoices(fs *flag.FlagSet) choiceFlags {
	notes := fs.String("notes", "", "delete or keep PowerPoint speaker notes")
	comments := fs.String("comments", "", "delete or keep comments")
	revisions := fs.String("revisions", "", "accept or keep tracked changes")
	hidden := fs.String("hidden", "", "delete or keep hidden text, slides or spreadsheet data")
	return choiceFlags{notes, comments, revisions, hidden, fs.String("links", "", "delete or keep XLSX hyperlinks")}
}

func (f choiceFlags) decisions() (office.Handler, error) {
	var h office.Handler
	for _, item := range []struct {
		value        *string
		name, action string
		target       *office.Decision
	}{
		{f.links, "links", "delete", &h.Links},
		{f.notes, "notes", "delete", &h.Notes},
		{f.comments, "comments", "delete", &h.Comments},
		{f.revisions, "revisions", "accept", &h.Revisions},
		{f.hidden, "hidden", "delete", &h.Hidden},
	} {
		d, err := choiceFlag(*item.value, item.name, item.action)
		if err != nil {
			return office.Handler{}, err
		}
		*item.target = d
	}
	return h, nil
}
