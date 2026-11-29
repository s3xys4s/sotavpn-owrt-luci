//go:build !linux

package coreupdate

import (
	"context"
	"net/http"
)

func requestClient(context.Context) *http.Client { return updateClient }
func ViaWANThenVPN(ctx context.Context, prepare func(context.Context) (Prepared, error)) (Prepared, error) {
	return prepare(ctx)
}
