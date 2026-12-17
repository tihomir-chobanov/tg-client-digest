package tgclient

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tg"
)

type terminalAuth struct {
	phone string
}

// Phone returns the configured phone number for Telegram authorization.
func (a terminalAuth) Phone(_ context.Context) (string, error) {
	return a.phone, nil
}

// Password prompts for the account's Telegram two-factor authentication password.
func (a terminalAuth) Password(_ context.Context) (string, error) {
	// Prompt for Telegram cloud 2FA password when enabled on the account
	fmt.Print("Enter 2FA password: ")
	reader := bufio.NewReader(os.Stdin)
	pass, err := reader.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(pass), nil
}

// AcceptTermsOfService accepts the Telegram terms presented during login.
func (a terminalAuth) AcceptTermsOfService(_ context.Context, tos tg.HelpTermsOfService) error {
	return nil
}

// SignUp rejects account creation because this client only supports existing accounts.
func (a terminalAuth) SignUp(_ context.Context) (auth.UserInfo, error) {
	return auth.UserInfo{}, fmt.Errorf("sign up is not supported")
}

// Code prompts for the Telegram login verification code.
func (a terminalAuth) Code(_ context.Context, _ *tg.AuthSentCode) (string, error) {
	// Prompt for the login verification code sent by Telegram
	fmt.Print("Enter Telegram login code: ")
	reader := bufio.NewReader(os.Stdin)
	code, err := reader.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(code), nil
}
