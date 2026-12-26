package delivery

import "context"

// Good: the interactive path answers people.
func Answer(ctx context.Context, a Adapter, id string, msg Message) error {
	return a.Update(ctx, id, msg)
}

// Good: the interactive path sends the confirmation code of a contact.
func SendCode(ctx context.Context, g Gateway, n Notification) error {
	return g.Notify(ctx, n)
}

func interactiveDirect(ctx context.Context, d DirectMessenger, msg Message) error {
	send := d.SendDirect // want: 3
	return send(ctx, msg)
}

func testRoot(ctx context.Context, e Editor, c editorClient, msg Message) error {
	if err := e.PublishEditorRoot(ctx, msg); err != nil {
		return err
	}
	return c.UpdateEditorRoot(ctx, "1", msg)
}

func testReply(ctx context.Context, e Editor, c editorClient, msg Message) error {
	if err := c.PublishEditorReply(ctx, msg); err != nil {
		return err
	}
	return e.UpdateEditorReply(ctx, "2", msg)
}

func removeTest(ctx context.Context, e Editor, msg Message) error {
	return e.RemoveEditorMessage(ctx, msg)
}
