package tgclient

import (
	"context"
	"errors"
	"fmt"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

const (
	maxCodeAttempts     = 3
	maxPasswordAttempts = 3
)

// CodeLoginHooks connects the phone-code login flow to a user interface (for example a bot chat).
type CodeLoginHooks struct {
	// AskCode is called after Telegram sent a login code to the account. retry is true after a wrong code.
	AskCode func(ctx context.Context, retry bool) (string, error)
	// AskPassword is called when the account has a 2FA password. retry is true after a wrong password.
	AskPassword func(ctx context.Context, retry bool) (string, error)
}

// LoginWithCode authorizes a new MTProto session with a phone number and a login code.
// The session is written to sessionPath. It returns the authorized user's ID.
func LoginWithCode(ctx context.Context, apiID int, apiHash, sessionPath, phone string, h CodeLoginHooks) (int64, error) {
	client := telegram.NewClient(apiID, apiHash, telegram.Options{
		SessionStorage: &telegram.FileSessionStorage{Path: sessionPath},
	})

	var userID int64
	err := client.Run(ctx, func(ctx context.Context) error {
		sent, err := client.Auth().SendCode(ctx, phone, auth.SendCodeOptions{})
		if err != nil {
			return fmt.Errorf("send code: %w", err)
		}
		sentCode, ok := sent.(*tg.AuthSentCode)
		if !ok {
			return fmt.Errorf("unexpected send code result %T", sent)
		}

		signedIn := false
		for attempt := 0; attempt < maxCodeAttempts && !signedIn; attempt++ {
			code, err := h.AskCode(ctx, attempt > 0)
			if err != nil {
				return err
			}

			_, err = client.Auth().SignIn(ctx, phone, code, sentCode.PhoneCodeHash)
			switch {
			case err == nil:
				signedIn = true
			case errors.Is(err, auth.ErrPasswordAuthNeeded):
				if err := submitPassword(ctx, client, h.AskPassword); err != nil {
					return err
				}
				signedIn = true
			case tgerr.Is(err, "PHONE_CODE_INVALID"):
				// Ask again.
			default:
				return fmt.Errorf("sign in: %w", err)
			}
		}
		if !signedIn {
			return errors.New("too many wrong login codes")
		}

		self, err := client.Self(ctx)
		if err != nil {
			return fmt.Errorf("get self: %w", err)
		}
		userID = self.ID
		return nil
	})
	if err != nil {
		return 0, err
	}
	return validateLoginResult(ctx, userID)
}

// validateLoginResult rejects an incomplete login while preserving context cancellation errors.
func validateLoginResult(ctx context.Context, userID int64) (int64, error) {
	if userID <= 0 {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return 0, ctxErr
		}
		return 0, errors.New("login did not complete")
	}
	return userID, nil
}

// submitPassword prompts for and verifies the account's 2FA password with bounded retries.
func submitPassword(ctx context.Context, client *telegram.Client, ask func(context.Context, bool) (string, error)) error {
	for attempt := 0; attempt < maxPasswordAttempts; attempt++ {
		pwd, err := ask(ctx, attempt > 0)
		if err != nil {
			return err
		}
		_, err = client.Auth().Password(ctx, pwd)
		if err == nil {
			return nil
		}
		if !errors.Is(err, auth.ErrPasswordInvalid) {
			return fmt.Errorf("2fa password: %w", err)
		}
	}
	return errors.New("2fa password: too many wrong attempts")
}
