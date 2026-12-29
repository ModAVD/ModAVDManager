package report

import (
	"context"

	"modavd/internal/hostdns"
)

func (*winHost) DNS(ctx context.Context) ([]hostdns.Result, error) { return hostdns.Check(ctx) }
