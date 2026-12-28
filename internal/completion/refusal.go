package completion

import "errors"

var ErrModelBudgetRefused = errors.New("model budget refused")
var ErrModelRateLimited = errors.New("model rate limited")
var ErrModelReplyUnreadable = errors.New("model reply unreadable")
var ErrModelContextExceeded = errors.New("model context window exceeded")
var ErrModelReplyRefused = errors.New("model refused the request")
