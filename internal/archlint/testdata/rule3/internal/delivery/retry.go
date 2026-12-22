package delivery

import "context"

// Bad: the delivery package, but not one of the allowed files.
func (w *Worker) Retry(ctx context.Context, msg Message) error {
	_, err := w.adapter.Publish(ctx, msg) // want: 3
	return err
}

func retryDirect(ctx context.Context, d DirectMessenger, msg Message) error {
	return d.SendDirect(ctx, msg) // want: 3
}

func retryEdit(ctx context.Context, d DirectMessenger, msg Message) error {
	return d.EditDirect(ctx, msg) // want: 3
}
