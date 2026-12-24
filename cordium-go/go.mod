module github.com/octelium/cordium/cordium-go

go 1.27.5

require (
	github.com/octelium/octelium/apis v0.55.0
	github.com/octelium/octelium/octelium-go v0.55.1-0.20261224050823-9e2e059ab9ea
	google.golang.org/grpc v1.85.0
	google.golang.org/protobuf v1.36.12
)

require (
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/oauth2 v0.36.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20260817212433-ac3dfec99bb1 // indirect
)

replace github.com/octelium/octelium/apis => ../apis
