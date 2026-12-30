package bmff

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"traceless/internal/format"
)

// The script ships with the binary. Neither document data nor metadata
// values appear in process arguments or container configuration.
//
//go:embed worker.py
var worker string

func (h Handler) run(b *format.Budget, data []byte, out io.Writer, op string, changes map[string]string) error {
	if err := h.validate(data); err != nil {
		return err
	}
	if err := b.Work(int64(len(data))); err != nil {
		return err
	}
	var color []byte
	if h == "HEIC" && (op == "strip" || op == "verify") {
		color = profile(data)
	}
	request, err := json.Marshal([]any{changes, color})
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	socket := "/var/run/docker.sock"
	if _, err = os.Stat(socket); err != nil {
		socket = filepath.Join(home, ".docker", "run", "docker.sock")
	}
	ctx, cancel := context.WithTimeout(b.Context(), 4*time.Minute)
	defer cancel()
	// #nosec G204 -- Fixed Docker invocation and embedded worker. The validated brand and internal operation are separate arguments.
	cmd := exec.CommandContext(ctx, "docker", "--host", "unix://"+socket, "run", "--rm", "--pull=never", "-i",
		"--network=none", "--log-driver=none", "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges",
		"--memory=1536m", "--memory-swap=1536m", "--pids-limit=96", "--cpus=2", "--tmpfs", "/tmp:rw,noexec,nosuid,nodev,size=768m,mode=1777",
		"traceless-media", "timeout", "225", "python3", "-I", "-c", worker, h.Name(), op)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}
	cmd.Stdin = io.MultiReader(bytes.NewReader(append(request, '\n')), bytes.NewReader(data))
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return errors.New("media processing requires local Docker")
	}
	limit := int64(maxFile)
	switch op {
	case "inspect":
		limit = maxReport
	case "set":
		limit = 32 << 20
	}
	n, copyErr := io.Copy(out, io.LimitReader(pipe, limit+1))
	if copyErr != nil || n > limit {
		cancel()
	}
	err = cmd.Wait()
	if copyErr != nil {
		return copyErr
	}
	if n > limit {
		return format.ErrLimit
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			switch exit.ExitCode() {
			case 10:
				return fmt.Errorf("%w: unsupported media layout, codec or color profile", format.ErrUnsupported)
			case 11:
				return invalid("media decoding failed")
			case 12:
				return fmt.Errorf("%w: decoded content changed", format.ErrUnsupported)
			case 13:
				return format.ErrLimit
			case 14:
				return fmt.Errorf("%w: could not update XMP", format.ErrUnsupported)
			}
		}
		return errors.New("media worker failed, check Docker and run docker build -t traceless-media tools/media")
	}
	return b.Work(n)
}
