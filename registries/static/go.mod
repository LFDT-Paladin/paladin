module github.com/LFDT-Paladin/paladin/registries/static

go 1.26.0

toolchain go1.26.12

require (
	github.com/LFDT-Paladin/paladin/common/go v0.0.0-00010101000000-000000000000
	github.com/LFDT-Paladin/paladin/sdk/go v0.0.0-20250828150332-fbc1c1bc663b
	github.com/LFDT-Paladin/paladin/toolkit v0.0.0-00010101000000-000000000000
	github.com/stretchr/testify v1.12.1
	golang.org/x/crypto v0.60.0
	golang.org/x/text v0.44.0
)

require (
	github.com/LFDT-Paladin/paladin/config v0.0.0-00010101000000-000000000000 // indirect
	github.com/aidarkhanov/nanoid v1.0.8 // indirect
	github.com/docker/go-units v0.5.0 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/hyperledger-firefly/common v1.6.2 // indirect
	github.com/hyperledger-firefly/signer v1.2.1 // indirect
	github.com/mattn/go-colorable v0.1.14 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
	github.com/mgutz/ansi v0.0.0-20200706080929-d51e80ef957d // indirect
	github.com/pkg/errors v0.9.1 // indirect
	github.com/sirupsen/logrus v1.10.2 // indirect
	github.com/x-cray/logrus-prefixed-formatter v0.5.2 // indirect
	go.uber.org/multierr v1.11.0 // indirect
	go.uber.org/zap v1.28.0 // indirect
	go.yaml.in/yaml/v3 v3.0.5 // indirect
	golang.org/x/net v0.63.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/term v0.48.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20260526163538-3dc84a4a5aaa // indirect
	google.golang.org/grpc v1.83.2 // indirect
	google.golang.org/protobuf v1.36.12 // indirect
	gopkg.in/natefinch/lumberjack.v2 v2.2.1 // indirect
	gopkg.in/tomb.v1 v1.0.0-20141024135613-dd632973f1e7 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
)

replace github.com/LFDT-Paladin/paladin/common/go => ../../common/go

replace github.com/LFDT-Paladin/paladin/sdk/go => ../../sdk/go

replace github.com/LFDT-Paladin/paladin/toolkit => ../../toolkit/go

replace github.com/LFDT-Paladin/paladin/config => ../../config
