package utils

import "errors"

// ErrTokenRejected means the server refused the access token itself, so every other
// request of the run would be refused too. Every platform reports it with these words.
var ErrTokenRejected = errors.New("the server rejected the access token, check that it is correct and has not expired")
