package completion

import "errors"

var ErrUnsupportedResponseSchema = errors.New("selected adapter does not support schema responses")
var ErrInvalidStructuredResponse = errors.New("invalid structured completion response")
