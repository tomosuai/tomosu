// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package errcheck

import "strings"

// httpStatuses are the standard status codes by their Go net/http name.
var httpStatuses = map[string]int{
	"Continue": 100, "SwitchingProtocols": 101, "OK": 200, "Created": 201, "Accepted": 202,
	"NoContent": 204, "PartialContent": 206, "MovedPermanently": 301, "Found": 302, "SeeOther": 303,
	"NotModified": 304, "TemporaryRedirect": 307, "PermanentRedirect": 308, "BadRequest": 400,
	"Unauthorized": 401, "PaymentRequired": 402, "Forbidden": 403, "NotFound": 404,
	"MethodNotAllowed": 405, "NotAcceptable": 406, "ProxyAuthRequired": 407, "RequestTimeout": 408,
	"Conflict": 409, "Gone": 410, "LengthRequired": 411, "PreconditionFailed": 412,
	"RequestEntityTooLarge": 413, "RequestURITooLong": 414, "UnsupportedMediaType": 415,
	"RequestedRangeNotSatisfiable": 416, "ExpectationFailed": 417, "Teapot": 418,
	"MisdirectedRequest": 421, "UnprocessableEntity": 422, "Locked": 423, "FailedDependency": 424,
	"TooEarly": 425, "UpgradeRequired": 426, "PreconditionRequired": 428, "TooManyRequests": 429,
	"RequestHeaderFieldsTooLarge": 431, "UnavailableForLegalReasons": 451,
	"InternalServerError": 500, "NotImplemented": 501, "BadGateway": 502, "ServiceUnavailable": 503,
	"GatewayTimeout": 504, "HTTPVersionNotSupported": 505, "InsufficientStorage": 507,
	"NetworkAuthenticationRequired": 511,
}

var httpByCamel = httpStatuses

// httpBySnake maps TOO_MANY_REQUESTS (Python HTTPStatus, Rust StatusCode,
// requests.codes upper-cased) to its code, with the common aliases.
var httpBySnake = func() map[string]int {
	m := map[string]int{}
	for k, v := range httpStatuses {
		m[snake(k)] = v
	}
	for k, v := range map[string]int{
		"PAYLOAD_TOO_LARGE": 413, "REQUEST_ENTITY_TOO_LARGE": 413, "URI_TOO_LONG": 414,
		"RANGE_NOT_SATISFIABLE": 416, "PROXY_AUTHENTICATION_REQUIRED": 407, "UNPROCESSABLE_CONTENT": 422,
		"HTTP_VERSION_NOT_SUPPORTED": 505, "IM_A_TEAPOT": 418, "OK": 200, "TOO_MANY": 429,
		"SERVER_ERROR": 500, "UNAVAILABLE": 503, "BAD": 400, "NOT_FOUND": 404,
	} {
		m[k] = v
	}
	return m
}()

var grpcCodes = map[string]bool{
	"OK": true, "CANCELLED": true, "UNKNOWN": true, "INVALID_ARGUMENT": true, "DEADLINE_EXCEEDED": true,
	"NOT_FOUND": true, "ALREADY_EXISTS": true, "PERMISSION_DENIED": true, "RESOURCE_EXHAUSTED": true,
	"FAILED_PRECONDITION": true, "ABORTED": true, "OUT_OF_RANGE": true, "UNIMPLEMENTED": true,
	"INTERNAL": true, "UNAVAILABLE": true, "DATA_LOSS": true, "UNAUTHENTICATED": true,
	"CANCELED": true, // Go spells it Canceled
}

// errnoByException maps Python exception classes and common library error
// types to the errno they stand for.
var errnoByException = map[string]string{
	"ConnectionRefusedError": "ECONNREFUSED", "ConnectionResetError": "ECONNRESET",
	"ConnectionAbortedError": "ECONNABORTED", "BrokenPipeError": "EPIPE", "TimeoutError": "ETIMEDOUT",
	"FileNotFoundError": "ENOENT", "PermissionError": "EACCES", "FileExistsError": "EEXIST",
	"InterruptedError": "EINTR", "BlockingIOError": "EAGAIN",
}

// errnoByKind maps Rust std::io::ErrorKind variants.
var errnoByKind = map[string]string{
	"ConnectionRefused": "ECONNREFUSED", "ConnectionReset": "ECONNRESET", "ConnectionAborted": "ECONNABORTED",
	"BrokenPipe": "EPIPE", "TimedOut": "ETIMEDOUT", "NotFound": "ENOENT", "PermissionDenied": "EACCES",
	"AlreadyExists": "EEXIST", "Interrupted": "EINTR", "WouldBlock": "EAGAIN", "AddrInUse": "EADDRINUSE",
	"StorageFull": "ENOSPC", "OutOfMemory": "ENOMEM",
}

// sqlStates are the PostgreSQL SQLSTATE codes v1 rules care about, with the
// exception and constant names drivers give them.
var sqlStates = map[string]string{
	"40001": "SerializationFailure", "40P01": "DeadlockDetected", "23505": "UniqueViolation",
	"23503": "ForeignKeyViolation", "23502": "NotNullViolation", "23514": "CheckViolation",
	"55P03": "LockNotAvailable", "57014": "QueryCanceled", "53300": "TooManyConnections",
	"57P01": "AdminShutdown", "08006": "ConnectionFailure", "08001": "SqlclientUnableToEstablishSqlconnection",
	"25P02": "InFailedSqlTransaction", "42P01": "UndefinedTable", "42703": "UndefinedColumn",
	"22001": "StringDataRightTruncation", "53100": "DiskFull", "53200": "OutOfMemory",
}

// sqlByName maps lower-cased names without underscores
// (serializationfailure, deadlockdetected) to their SQLSTATE.
var sqlByName = func() map[string]string {
	m := map[string]string{}
	for code, name := range sqlStates {
		m[strings.ToLower(name)] = code
	}
	m["deadlock"] = "40P01"
	m["querycancelled"] = "57014"
	return m
}()
