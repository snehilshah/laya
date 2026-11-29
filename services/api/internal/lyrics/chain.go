package lyrics

import (
	"context"
	"errors"

	librespot "github.com/devgianlu/go-librespot"
)

// Step pairs a Provider with a short name used in log messages.
type Step struct {
	Name     string
	Provider Provider
}

// Chain runs providers in order. On ErrNotFound or ErrRateLimited it
// tries the next provider; on other errors it logs and continues
// (lyrics are optional — we should never abort a download for them).
// Returns (nil, nil) when every provider misses.
type Chain struct {
	Steps []Step
	Log   librespot.Logger
}

func (c *Chain) Get(ctx context.Context, q Query) (*Lyrics, error) {
	for _, step := range c.Steps {
		if step.Provider == nil {
			continue
		}
		lyr, err := step.Provider.Get(ctx, q)
		if err == nil {
			if lyr != nil {
				return lyr, nil
			}
			continue
		}
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if errors.Is(err, ErrRateLimited) {
			if c.Log != nil {
				c.Log.Warnf("%s lyrics rate-limited; falling through", step.Name)
			}
			continue
		}
		if c.Log != nil {
			c.Log.Warnf("%s lyrics: %v (trying next)", step.Name, err)
		}
	}
	return nil, nil
}
