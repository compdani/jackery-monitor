// Package jackery provides the native Jackery cloud client behind a narrow
// interface for device integrations.
package jackery

import "context"

type Client interface {
	Call(context.Context, string, map[string]any) (map[string]any, error)
}
type Device interface {
	Poll(context.Context) (map[string]any, error)
	SetOutput(context.Context, string, bool) error
}
type Switch interface {
	SetPower(context.Context, string, bool) error
}
