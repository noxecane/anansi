module github.com/noxecane/anansi

go 1.25.0

// Pre-releases from 2020-21, never released; their tags are deleted.
retract [v1.0.0-rc1, v1.0.0-rc4]

require (
	github.com/go-chi/chi/v5 v5.4.0
	github.com/go-jose/go-jose/v3 v3.0.5
	github.com/json-iterator/go v1.1.12
	github.com/redis/go-redis/v9 v9.3.0
	github.com/rs/zerolog v1.31.0
	syreclabs.com/go/faker v1.2.3
)

require (
	github.com/cespare/xxhash/v2 v2.2.0 // indirect
	github.com/dgryski/go-rendezvous v0.0.0-20200823014737-9f7001d12a5f // indirect
	github.com/google/go-cmp v0.6.0 // indirect
	github.com/mattn/go-colorable v0.1.13 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
	github.com/modern-go/concurrent v0.0.0-20180306012644-bacd9c7ef1dd // indirect
	github.com/modern-go/reflect2 v1.0.2 // indirect
	github.com/stretchr/testify v1.8.1 // indirect
	golang.org/x/crypto v0.52.0 // indirect
	golang.org/x/sys v0.45.0 // indirect
)
