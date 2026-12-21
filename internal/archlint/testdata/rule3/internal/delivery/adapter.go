package delivery

import "context"

type Message struct {
	Text string
}

// Adapter is the messenger adapter: Publish sends a Root message, Update edits it, Reply sends into its thread.
type Adapter interface {
	Publish(ctx context.Context, msg Message) (string, error)
	Update(ctx context.Context, id string, msg Message) error
	Reply(ctx context.Context, id string, msg Message) (string, error)
}

type Notification struct {
	Contact string
	Text    string
}

// Gateway is the Notification gateway: Notify sends a notification to a person.
type Gateway interface {
	Notify(ctx context.Context, n Notification) error
}

type DirectMessenger interface {
	SendDirect(ctx context.Context, msg Message) error
	EditDirect(ctx context.Context, msg Message) error
}
