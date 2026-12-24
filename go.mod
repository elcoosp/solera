module github.com/elcoosp/solera

go 1.27

toolchain go1.27.5

require (
	go.opentelemetry.io/otel/metric v1.34.0
	go.opentelemetry.io/otel/trace v1.34.0
	go.uber.org/goleak v1.3.0
	golang.org/x/sys v0.51.0
	pgregory.net/rapid v1.3.0
)

require go.opentelemetry.io/otel v1.34.0 // indirect
