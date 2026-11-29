// Package ton is telesrv's real TON blockchain boundary.
//
// It is intentionally small: it knows how to reach a TON network (the public
// lite-server pool and/or a set of operator-provided lite servers), how to read
// an account's balance and sequence number, how to submit a signed external
// message, and what a configurable gas policy looks like. It does NOT know
// anything about telesrv's wallet, star gifts, usernames or ledger: those
// semantics live in the feature packages that consume this one.
//
// Nothing here connects to a network until the first call is made, so a process
// that never exercises the chain never opens a socket. The zero value is not
// usable; construct a Client with NewClient and Close it on shutdown.
package ton
