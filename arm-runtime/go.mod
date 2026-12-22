module github.com/cloud-droid-hub/cloud-droid-prebuilts-toolchain/arm-runtime

go 1.27.0

require (
	github.com/cloud-droid-hub/cloud-droid-build/work v0.1.16
	github.com/klauspost/compress v1.20.5
	github.com/ulikunitz/xz v0.5.15
	golang.org/x/sys v0.50.0
)

replace github.com/cloud-droid-hub/cloud-droid-build/work => ../../build/work
