module github.com/metis-lang-dev/metis-agent/go

go 1.24.0

require (
	github.com/gorilla/websocket v1.5.3
	gopkg.in/yaml.v3 v3.0.1
)

require gopkg.in/check.v1 v1.0.0-20201130134442-10cb98267c6c // indirect

require (
	github.com/kr/pretty v0.3.1 // indirect
	github.com/metis-lang-dev/metis-worlds/libs/semantic-world/go v0.0.0-20261201164721-bae4d8ed38d1
)

replace github.com/metis-lang-dev/metis-worlds/libs/semantic-world/go => ../../metis-worlds/libs/semantic-world/go

require github.com/metis-lang-dev/metis-runtime v0.0.0-20261204161808-e8639311838c

replace github.com/metis-lang-dev/metis-runtime => ../../metis-runtime
