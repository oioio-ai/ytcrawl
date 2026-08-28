package pipeline

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

func execLookPath(name string) (string, error) {
	return exec.LookPath(name)
}

func runStep(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		detail := strings.TrimSpace(string(out))
		if len(detail) > 300 {
			detail = detail[len(detail)-300:]
		}
		return fmt.Errorf("%w: %s", err, detail)
	}
	return nil
}
