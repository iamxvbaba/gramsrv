package rpc

import (
	"errors"

	"github.com/iamxvbaba/td/tgerr"

	"telesrv/internal/domain"
)

// Error codes for the bots.* management RPCs (same convention as errors.go, kept in a separate file for easier maintenance of the bot module).
func userBotRequiredErr() error  { return tgerr.New(400, "USER_BOT_REQUIRED") }
func userBotInvalidErr() error   { return tgerr.New(400, "USER_BOT_INVALID") }
func botInvalidErr() error       { return tgerr.New(400, "BOT_INVALID") }
func botAppBotInvalidErr() error { return tgerr.New(400, "BOT_APP_BOT_INVALID") }
func botAppInvalidErr() error    { return tgerr.New(400, "BOT_APP_INVALID") }
func botAppShortNameInvalidErr() error {
	return tgerr.New(400, "BOT_APP_SHORTNAME_INVALID")
}
func botCommandInvalidErr() error    { return tgerr.New(400, "BOT_COMMAND_INVALID") }
func botMenuButtonInvalidErr() error { return tgerr.New(400, "BUTTON_INVALID") }
func botCreateLimitExceededErr() error {
	return tgerr.New(400, "BOT_CREATE_LIMIT_EXCEEDED")
}
func managerPermissionMissingErr() error { return tgerr.New(400, "MANAGER_PERMISSION_MISSING") }
func methodInvalidErr() error            { return tgerr.New(400, "METHOD_INVALID") }
func rightsNotModifiedErr() error        { return tgerr.New(400, "RIGHTS_NOT_MODIFIED") }
func botVerifierForbiddenErr() error     { return tgerr.New(403, "BOT_VERIFIER_FORBIDDEN") }
func userPermissionDeniedErr() error     { return tgerr.New(403, "USER_PERMISSION_DENIED") }

// setCustomVerificationErr maps the third-party verification domain errors onto TL.
//
// The public method documents only BOT_INVALID, BOT_VERIFIER_FORBIDDEN and
// PEER_ID_INVALID. Domain detail must not leak invented error names that official
// clients do not handle.
func setCustomVerificationErr(err error) error {
	switch {
	case errors.Is(err, domain.ErrVerifierForbidden),
		errors.Is(err, domain.ErrVerifierNotFound),
		errors.Is(err, domain.ErrVerificationIconNotFound),
		errors.Is(err, domain.ErrVerificationIconInactive),
		errors.Is(err, domain.ErrVerificationIconInvalid),
		errors.Is(err, domain.ErrVerifierDescriptionForbidden),
		errors.Is(err, domain.ErrCustomVerificationRequestInvalid),
		errors.Is(err, domain.ErrCustomVerificationLimit):
		return botVerifierForbiddenErr()
	case errors.Is(err, domain.ErrCustomVerificationTargetInvalid):
		return peerIDInvalidErr()
	case errors.Is(err, domain.ErrBotNotFound), errors.Is(err, domain.ErrVerifierSettingsInvalid):
		return botInvalidErr()
	default:
		return internalErr()
	}
}

func setBotCommandsErr(err error) error {
	if errors.Is(err, domain.ErrBotCommandInvalid) {
		return botCommandInvalidErr()
	}
	if errors.Is(err, domain.ErrBotNotFound) {
		return userBotRequiredErr()
	}
	return internalErr()
}

func setBotInfoErr(err error) error {
	if errors.Is(err, domain.ErrBotInfoInvalid) || errors.Is(err, domain.ErrBotNotFound) {
		return botInvalidErr()
	}
	return internalErr()
}

// setBotSettingsErr maps the bots.setBotSettings domain errors onto TL.
func setBotSettingsErr(err error) error {
	switch {
	case errors.Is(err, domain.ErrBotInlinePlaceholderInvalid):
		return tgerr.New(400, "BOT_INLINE_PLACEHOLDER_INVALID")
	case errors.Is(err, domain.ErrBotInlineFeedbackInvalid):
		return tgerr.New(400, "BOT_INLINE_FEEDBACK_INVALID")
	case errors.Is(err, domain.ErrBotCallbackModeInvalid):
		return tgerr.New(400, "BOT_CALLBACK_MODE_INVALID")
	case errors.Is(err, domain.ErrBotNotFound):
		return botInvalidErr()
	default:
		return internalErr()
	}
}

func setBotMenuButtonErr(err error) error {
	if errors.Is(err, domain.ErrBotMenuButtonInvalid) {
		return botMenuButtonInvalidErr()
	}
	if errors.Is(err, domain.ErrBotMenuButtonUserInvalid) {
		return userIDInvalidErr()
	}
	if errors.Is(err, domain.ErrBotNotFound) {
		return userBotRequiredErr()
	}
	return internalErr()
}

func botUsernameErr(err error) error {
	switch {
	case errors.Is(err, domain.ErrBotUsernameInvalid):
		return usernameInvalidErr()
	case errors.Is(err, domain.ErrUsernameOccupied):
		return usernameOccupiedErr()
	default:
		return internalErr()
	}
}

func createBotErr(err error) error {
	switch {
	case errors.Is(err, domain.ErrBotUsernameInvalid):
		return usernameInvalidErr()
	case errors.Is(err, domain.ErrUsernameOccupied):
		return usernameOccupiedErr()
	case errors.Is(err, domain.ErrBotsTooMany):
		return botCreateLimitExceededErr()
	case errors.Is(err, domain.ErrBotNameInvalid):
		return firstNameInvalidErr()
	default:
		return internalErr()
	}
}

func exportBotTokenErr(err error) error {
	if errors.Is(err, domain.ErrBotNotFound) {
		return botInvalidErr()
	}
	return internalErr()
}
