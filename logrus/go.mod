module github.com/cronitorio/cronitor-go/logrus

go 1.21

require (
	github.com/cronitorio/cronitor-go/v2 v2.0.1
	github.com/sirupsen/logrus v1.9.3
)

require (
	golang.org/x/sys v0.0.0-20220715151400-c0bba94af5f8 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
)

replace github.com/cronitorio/cronitor-go/v2 => ../
