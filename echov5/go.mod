module github.com/cronitorio/cronitor-go/echov5

go 1.25.0

require github.com/cronitorio/cronitor-go/v2 v2.1.0

require (
	github.com/labstack/echo/v5 v5.4.7
	golang.org/x/time v0.15.0 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
)

replace github.com/cronitorio/cronitor-go/v2 => ../
