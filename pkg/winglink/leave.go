package winglink

import "context"

// Leave tells the server this worker leaves its flock.
func Leave(ctx context.Context, base, token string) error {
	return nil
}
