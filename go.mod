module midrive.local/cli

go 1.24

replace github.com/Guyuepp/xiaomi-drive-go => ./third_party/xiaomi-drive-go

replace github.com/chzyer/readline => ./third_party/readline

require (
	github.com/Guyuepp/xiaomi-drive-go v0.1.0
	github.com/chzyer/readline v1.5.1
	github.com/spf13/pflag v1.0.6
)

require (
	github.com/hanwen/go-fuse/v2 v2.5.1 // indirect
	golang.org/x/sys v0.0.0-20220520151302-bc2c85ada10a // indirect
	rsc.io/qr v0.2.0 // indirect
)
