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

type Editor interface {
	PublishEditorRoot(context.Context, Message) error
	UpdateEditorRoot(context.Context, string, Message) error
	PublishEditorReply(context.Context, Message) error
	UpdateEditorReply(context.Context, string, Message) error
	RemoveEditorMessage(context.Context, Message) error
}

type editorClient struct{}

func (editorClient) PublishEditorRoot(context.Context, Message) error        { return nil }
func (editorClient) UpdateEditorRoot(context.Context, string, Message) error { return nil }

func (editorClient) PublishEditorReply(context.Context, Message) error        { return nil }
func (editorClient) UpdateEditorReply(context.Context, string, Message) error { return nil }

func (editorClient) RemoveEditorMessage(context.Context, Message) error { return nil }

func bypass(ctx context.Context, e Editor, c editorClient, msg Message) {
	_ = e.PublishEditorRoot(ctx, msg)     // want: 3
	_ = c.UpdateEditorRoot(ctx, "1", msg) // want: 3
	send := c.PublishEditorRoot           // want: 3
	edit := e.UpdateEditorRoot            // want: 3
	_ = send(ctx, msg)
	_ = edit(ctx, "1", msg)
	_ = c.PublishEditorReply(ctx, msg)     // want: 3
	_ = e.UpdateEditorReply(ctx, "2", msg) // want: 3
	reply := e.PublishEditorReply          // want: 3
	update := c.UpdateEditorReply          // want: 3
	_ = reply(ctx, msg)
	_ = update(ctx, "2", msg)
	_ = e.RemoveEditorMessage(ctx, msg) // want: 3
	_ = c.RemoveEditorMessage(ctx, msg) // want: 3
	remove := c.RemoveEditorMessage     // want: 3
	other := e.RemoveEditorMessage      // want: 3
	_ = remove(ctx, msg)
	_ = other(ctx, msg)
}
