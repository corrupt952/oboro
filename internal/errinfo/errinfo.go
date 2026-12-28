// Package errinfo shares internal error metadata with cmd/lua without exposing it in the public API.
package errinfo

var Described func(err error) bool
