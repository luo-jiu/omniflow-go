//go:build !darwin

package cli

import (
	"context"
	"net"
)

func dialCLIAuthorization(context.Context) (net.Conn, error) {
	return nil, cliMessageError{key: "error.cliSession.unsupported"}
}
