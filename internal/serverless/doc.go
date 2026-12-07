// Package serverless implements the optional Telegram Serverless (tgcloud)
// management API, so the official @tgcloud/cli can deploy and run bot projects
// against gramsrv.
//
// The API follows the CLI's undocumented contract (see @tgcloud/cli): a
// Bearer app<id>:<secret> token, an { ok, result } / { ok, error_type, ... }
// envelope, and endpoints under /{appId}/manage/* plus a public /capabilities
// descriptor. It is mounted on the public-link listener only when explicitly
// enabled, so a deployment that never opts in is completely unaffected.
//
// JavaScript execution is not implemented here yet; Engine exists so the
// sandboxed V8 runtime can replace the StubEngine without changing this surface.
package serverless
