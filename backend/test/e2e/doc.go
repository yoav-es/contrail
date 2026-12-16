// Package e2e holds black-box end-to-end tests for the Contrail binaries.
//
// The tests are written from the specs only (docs/specs/*.md and
// api/openapi.yaml), never from the implementation. They build the real
// cmd/api and cmd/importer binaries, run them against a migrated PostGIS
// from testdb, and check what a client or an operator can observe: HTTP
// responses, exit codes, stdout, and database contents.
//
// Run them with:
//
//	go test ./test/e2e/ -count=1 -v
//
// They need Docker and are skipped under -short.
package e2e
