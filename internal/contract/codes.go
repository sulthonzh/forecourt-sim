// SPDX-License-Identifier: Apache-2.0
package contract

// The eight wire error codes, frozen by contracts/v1/common.json's
// errorCode registry (wave 2a). Production code references these
// constants instead of repeating the literals; internal/style's
// codes guard fails any production file that re-introduces one. The
// values are the wire bytes: renaming a constant is free, changing a
// value is a contract break.
const (
	CodeBadRequest         = "bad_request"
	CodeNotFound           = "not_found"
	CodeUnknownType        = "unknown_type"
	CodeUnsupportedVersion = "unsupported_version"
	CodeInternalError      = "internal_error"
	CodeRateLimited        = "rate_limited"
	CodeStockShortage      = "stock_shortage"
	CodeTankCapacity       = "tank_capacity"
)
