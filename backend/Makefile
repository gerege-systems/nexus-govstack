# The platform reads an unset ENVIRONMENT as production (config.IsProduction),
# so a bare `go test ./...` runs the suite with production cookies, CSRF and
# metrics rules and fails dozens of tests that expect the test environment.
# Run the suite from here instead.
TEST_DATABASE_URL ?= postgres://postgres:postgrespassword@localhost:5432/nexus_platform_test?sslmode=disable

.PHONY: test vet build

test:
	ENVIRONMENT=test TEST_DATABASE_URL='$(TEST_DATABASE_URL)' go test ./...

vet:
	go vet ./...

build:
	go build ./...
