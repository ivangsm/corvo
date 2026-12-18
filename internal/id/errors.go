package id

import "errors"

// ErrInvalidPrefix is returned when an identifier prefix is empty, too long, or contains characters
// other than lowercase ASCII letters and digits.
var ErrInvalidPrefix = errors.New("invalid identifier prefix")
