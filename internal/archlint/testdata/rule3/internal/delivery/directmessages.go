package delivery

import "context"

func sendDirect(ctx context.Context, d DirectMessenger, msg Message) error {
	return d.SendDirect(ctx, msg)
}

func editDirect(ctx context.Context, d DirectMessenger, msg Message) error {
	return d.EditDirect(ctx, msg)
}
