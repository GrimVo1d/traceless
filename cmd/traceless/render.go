package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"traceless/internal/format/pdf"
)

var nativePDF func(context.Context) (*exec.Cmd, error)

// Force a local Unix socket even if the caller selected a remote Docker
// context. No source path or host mount is exposed to the renderer.
func renderPDF(ctx context.Context) pdf.Render {
	return func(data []byte, showWidgets bool, consume func(io.Reader) error) error {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		socket := "/var/run/docker.sock"
		if _, err := os.Stat(socket); err != nil {
			socket = filepath.Join(home, ".docker", "run", "docker.sock")
		}
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "docker", "--host", "unix://"+socket, "run", "--rm", "--pull=never", "-i", "--network=none", "--log-driver=none", "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--memory=512m", "--pids-limit=32", "--cpus=2", "--tmpfs", "/tmp:rw,noexec,nosuid,size=64m,mode=1777", "traceless-docxcheck", "timeout", "75", "pdftoppm", "-r", "144", "-cropbox")
		if !showWidgets {
			cmd.Args = append(cmd.Args, "-hide-annotations")
		}
		cmd.Args = append(cmd.Args, "-")
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}
		if nativePDF != nil && !showWidgets {
			cmd, err = nativePDF(ctx)
			if err != nil {
				return err
			}
			cmd.Env = []string{"PATH=/usr/bin:/bin"}
		}
		cmd.Stdin = bytes.NewReader(data)
		var warnings bytes.Buffer
		cmd.Stderr = &diagnostics{&warnings}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return err
		}
		if err = cmd.Start(); err != nil {
			return errors.New("PDF rendering requires local Docker and the traceless-docxcheck image")
		}
		err = consume(stdout)
		if err != nil {
			cancel()
		}
		wait := cmd.Wait()
		if warnings.Len() > 0 || wait != nil && err == nil {
			if nativePDF != nil && !showWidgets {
				return errors.New("macOS PDF renderer failed or reported a warning")
			}
			return errors.New("PDF renderer failed or warned, check local Docker and the traceless-docxcheck image")
		}
		return err
	}
}

// Never echo document-controlled diagnostics or accumulate arbitrary output.
type diagnostics struct{ buf *bytes.Buffer }

func (d *diagnostics) Write(p []byte) (int, error) {
	if len(p) > 0 && d.buf.Len() == 0 {
		d.buf.WriteByte(1)
	}
	return len(p), nil
}
