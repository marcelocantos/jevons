module github.com/marcelocantos/jevons/internal

go 1.26.0

require github.com/marcelocantos/sqlpipe/go/sqlpipe v0.0.0

require golang.org/x/image v0.45.0

require gopkg.in/yaml.v3 v3.0.1 // indirect

require (
	github.com/coder/websocket v1.8.15
	github.com/pierrec/lz4/v4 v4.1.25 // indirect
	golang.org/x/sys v0.47.0
	golang.org/x/text v0.45.0
)

replace github.com/marcelocantos/sqlpipe/go/sqlpipe => ../vendor/github.com/marcelocantos/sqlpipe/go/sqlpipe
