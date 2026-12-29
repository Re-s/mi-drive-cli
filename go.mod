module midrive.local/cli

go 1.24

replace github.com/Guyuepp/xiaomi-drive-go => ./third_party/xiaomi-drive-go

require (
	github.com/Guyuepp/xiaomi-drive-go v0.1.0
	github.com/spf13/pflag v1.0.6
)

require rsc.io/qr v0.2.0 // indirect
