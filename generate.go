package main

// Format the examples and generate the documentation in docs/ from the provider's schema
// and examples/. Run with `go generate ./...` or `make generate`.

//go:generate terraform fmt -recursive ./examples/
//go:generate go tool tfplugindocs generate --provider-name paradime
