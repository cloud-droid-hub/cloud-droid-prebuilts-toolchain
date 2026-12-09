// Copyright (c) 2025-2026 fei_cong(https://github.com/feicong/feicong-course)
package main

import "strings"

func origin(in input) string {
	if in.URL != "" {
		return in.URL
	}
	name := in.Name
	for _, prefix := range []string{"build-tools_", "platform-", "cmake-", "android-ndk-", "repository2-"} {
		if strings.HasPrefix(name, prefix) {
			return "https://dl.google.com/android/repository/" + name
		}
	}
	if name == "android-build-tools-37.0.0-linux-arm64-20260618.tar.xz" {
		return "https://github.com/Commit451/android-arm-build-tools/releases/download/platform-tools-37.0.0/" + name
	}
	if name == "LLVM-22.1.8-macOS-ARM64.tar.xz" {
		return "https://github.com/llvm/llvm-project/releases/download/llvmorg-22.1.8/" + name
	}
	if name == "LLVM-LICENSE.TXT" {
		return "https://raw.githubusercontent.com/llvm/llvm-project/llvmorg-22.1.8/LICENSE.TXT"
	}
	return ""
}
