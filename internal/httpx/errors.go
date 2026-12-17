package httpx

import (
	"errors"
	"net/url"
)

// WithoutURL removes the URL from a wrapped net/url error before it is logged.
func WithoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}
