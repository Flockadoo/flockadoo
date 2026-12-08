package setup

import (
	"context"
	"errors"
	"io"

	"github.com/Flockadoo/flockadoo/internal/config"
)

// flockDeps is what `flockadoo flock` needs. Tests replace each part.
type flockDeps struct {
	Config       *config.Config
	Leave        func(ctx context.Context, base, token string) error
	StopWinglink func(ctx context.Context) error
	Save         func(*config.Config) error
	Out          io.Writer
}

func runFlock(ctx context.Context, args []string, d flockDeps) error {
	return errors.New("not implemented")
}
