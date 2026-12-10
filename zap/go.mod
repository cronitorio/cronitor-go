module github.com/cronitorio/cronitor-go/zap

go 1.21

require (
	github.com/cronitorio/cronitor-go/v2 v2.1.0
	go.uber.org/zap v1.27.0
)

require (
	go.uber.org/multierr v1.10.0 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
)

replace github.com/cronitorio/cronitor-go/v2 => ../
