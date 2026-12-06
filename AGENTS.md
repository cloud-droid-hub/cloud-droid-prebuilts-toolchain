# AGENTS.md

`cloud-droid-prebuilts-toolchain`保存`cloud-droid-hub`本地与Docker构建使用的全部工具链源码、包装入口、裁剪生成器、测试及宿主原生工具链。主仓登记路径为`toolchains`，远端固定为公开`https://github.com/cloud-droid-hub/cloud-droid-prebuilts-toolchain.git`。

## 分支与目录

- 日常开发与发布只在`main`分支提交和推送；另外在远端保留冻结分支`with-rust`（保留含Rust 1.97.1的完整9组件状态，供Cloud Droid APatch管理器组件`apd`编译、NothingPhone2a安卓16云机与Samsung Galaxy S25 Ultra安卓16云机`CONFIG_RUST=y`内核构建等专项场景切换使用），不创建其它长期分支。
- 三个顶层宿主目录固定为`darwin-arm64/`、`linux-arm64/`和`linux-amd64/`。每个目录只发布与目录名一致的宿主可执行文件。共用脚本、`aidl36/`、`arm-runtime/`、`llvm22-pack/`、`jdk-trim/`、`trim-pack/`、`python-trim/`及相应测试同属本仓，不放回主仓通用目录。
- macOS只允许arm64宿主。Linux同时保留arm64与amd64原生构建工具；Linux amd64不表示支持运行云机。
- 不得提交跨宿主架构编译器，不得在安装或验证失败时切换到系统编译器。
- 主仓接入时优先复用本机已有Git对象和工作树，不得为了重新组织目录重复下载大归档。
- 干净的detached组件工作树与主仓已提交的`toolchains`引用一致时，构建与初始化按该对象读取，不要求等于较新的`origin/main`，不自动改变登记版本或本地分支；开发提交仍只使用`main`。
- 本仓只维护根目录这一份规则入口，三个宿主目录共同遵守；平台使用说明保留在各自`README.md`。

## 固定工具链

- Python固定为CPython`3.14.8`，取Astral`python-build-standalone`的`20261009`完整`pgo+lto`归档，三个宿主均安装到`python314/`。本仓`python-trim/`从固定摘要输入生成`python314-build-v1`归档，只移除构建对象、libpython静态副本、测试、字节码缓存和手册；解释器、运行库、标准库、pip、ensurepip、venv、头文件与完整上游许可证保持。缺失、版本或架构不符时明确失败。
- Go统一固定为`1.27.3`，三个宿主分别登记官方原包并默认安装到`go127/`，不再发布或保留`go126/`。
- LLVM 22在macOS使用`22.1.8`，Linux使用Ubuntu 26.04的`22.1.2`。Clang与LLD必须来自同一个LLVM目录。
- 三个宿主目录在`main`分支不再发布LLVM 19、Bazel 8.5.1与Rust 1.97.1；宿主与Android目标构建统一使用本仓裁剪后的LLVM 22目录与Go 1.27.3。需要Rust 1.97.1的专项构建（如Cloud Droid APatch管理器组件`apd`编译、NothingPhone2a安卓16云机与Samsung Galaxy S25 Ultra安卓16云机`CONFIG_RUST=y`内核构建）请切换至远端`with-rust`分支或历史标签`v0.23.0`；需要更旧工具链时从Git历史取回，不在`main`重新登记。
- Android NDK固定为r29 revision`29.0.14206865`，NDK内Clang与LLD主版本固定为21。NDK内容只保留Android arm64目标所需的头文件、库、构建元数据、许可证与必要宿主工具。
- Linux arm64没有Google官方宿主包时，只使用本目录LLVM 22与NDK目标sysroot、Clang 21 resource目录，不能运行其它宿主架构的NDK程序。
- JDK固定为Temurin 21 LTS `21.0.12.1+1`，裁剪构建配置为`jdk21-build-v1`，安装目录为`jdk21/`。保留所有运行模块、原版程序、`ct.sym`、JNI头文件、配置和许可证，只移除`jmods/`、`man/`与`lib/src.zip`。本仓`jdk-trim/`从固定摘要的完整上游包或原始分片自动生成及核验归档，不使用手工删除后的目录作输入；需要JDK模块链接时另外提供完整上游包中的`jmods/`。
- AOSP15接口生成工具固定为`android-15.0.0_r36`的AIDL与HIDL，统一安装到`aosp15/`。macOS仅保留原始通用程序的arm64部分，Linux沿用对应宿主原始字节；运行库、来源元数据和许可证随包发布。
- 系统、HAL与源码App构建共用`sdk37/`这一套Android SDK，保持标准SDK根布局，归档为`payload/sdk37/android-sdk-37.0.0-<宿主>.tar.gz`分片。macOS arm64与Linux amd64包含Build Tools 34.0.0、35.0.0、35.0.1、36.0.0、37.0.0，Platform `android-34` r3、`android-35` r2、`android-36` r2、`android-37.0` r2，CMake 3.22.1与4.1.2；Linux arm64只含Build Tools 37.0.0与上述Platform，其它Build Tools版本与CMake没有登记的arm64来源。Platform android-36保留`optional/libbinder_ndk_cpp`头文件。内容只取Google仓库XML登记的官方zip，Linux arm64原生程序取已登记的Commit451 37.0.0原始字节；macOS只保留arm64部分，Linux amd64保持官方字节；官方zip缺少`package.xml`的包按官方仓库XML条目补齐。不含NDK，由主项目在构建时把登记`ndk29/`放进每次新建的SDK视图。组件内容变化时改用新的安装目录名，不原地替换已安装目录。
- Rust 1.97.1（含`aarch64-linux-android`标准库，内部LLVM 22.1.6）已从`main`分支移除并完整保留在远端`with-rust`分支及历史标签`v0.23.0`；使用`with-rust`分支时仍须从登记目录安装，不得调用rustup联网安装或静默回退系统Rust。
- Bash固定为`5.3.15(1)-release`，安装到`bash53/`。三个宿主程序取`feicong/bash-static`成功构建的原始字节；Linux为无解释器、无动态依赖的静态ELF，macOS为arm64 Mach-O并使用系统运行库。随包保留GNU GPLv3，Linux另外保留musl许可证。`install`和`check`可用`--component bash53`仅处理Bash，供主项目的POSIX冷启动入口安装项目解释器，不能回退到系统Bash。

三个宿主的安装程序和NDK输入分别遵守以下限制；从仓库根调用安装程序时，`--repo`必须指向对应的宿主目录。

| 宿主目录 | `bin/cdh-toolchain`格式 | NDK输入 |
| --- | --- | --- |
| `darwin-arm64/` | Mach-O arm64静态Go程序 | 保留`darwin-x86_64`内部目录名，宿主程序全部为Mach-O arm64 |
| `linux-arm64/` | ELF aarch64静态Go程序 | 仅保留Android arm64目标sysroot、运行库、元数据和Clang 21 resource；编译使用同目录LLVM 22，不能执行amd64程序 |
| `linux-amd64/` | ELF x86-64静态Go程序 | 保留Android arm64目标输入和amd64宿主必需的Clang、LLD 21程序 |

## 归档与安装

- 新发布的归档分片必须小于50,000,000字节，使用普通Git对象，不使用Git LFS，也不把GitHub Release附件作为唯一来源。Go`1.27.3`使用40,000,000字节分片，保留官方原包字节与完整摘要。
- 每个归档和分片必须在对应宿主目录的类型化Go目录中登记大小与SHA-256。不得新增JSON、YAML或TOML静态配置。
- `<host>/bin/cdh-toolchain`必须是对应宿主的原生静态Go程序。它从`--repo`指定的宿主目录读取分片，在目标父目录内创建暂存目录，校验后原子发布。
- 默认初始化每次核对旧的主仓`output/toolchains/<host>/`。已登记组件核验后以不覆盖重命名迁移，只有完整内容相同的重复组件才清理；未知、不同、身份变化及仍在使用的对象保留并报告，完整初始化有残留时失败。指定单个组件的冷启动保留其它旧组件。三个宿主共同消费本地`rehome/`模块，macOS占用检查用系统`lsof`，Linux用当前用户的`/proc`，不引入外部安装工具，不依赖Git元数据。
- 初始化遇到没有`cdh-jdk-trim.txt`的旧`jdk21/`时，先展开并完整核验登记JDK候选，再通过目录句柄原子换位；旧目录保持内容、权限及身份，保存在安装根的`jdk21-original/`。已有备份、损坏裁剪标记、归档或候选不符时拒绝，不覆盖或删除原件。
- 初始化完整核验已有`sdkapp37/`后，通过目录句柄原子迁移至`sdk37/`，保留其内容及身份。已有不符合完整SDK登记的`sdk37/`时保存在`sdk37-original/`；已有备份、损坏输入或两个有效安装时拒绝，不删除或覆盖原件。
- 安装目录统一为`0755`，普通静态文件统一为`0644`，可执行文件统一为`0755`。许可证与上游通知不得裁掉。
- 禁止使用系统`/tmp`或其它仓外临时目录。工具链安装、构建缓存与通用验证暂存内容统一放主仓`output/target/common/`；设备调用产生的设备专用文件放主仓`output/target/<device-id>/`，组件源码目录不生成`build/`、`output/`或`dist/`。

## 代码与测试

- 组件根模块覆盖包装入口测试及`python-trim/`；三个宿主目录及`rehome/`、`arm-runtime/`、`llvm22-pack/`、`jdk-trim/`、`trim-pack/`是互相独立的Go模块，最低Go版本为1.27。生成器按已登记相对路径绑定主仓`build/work`模块的工作根接口，不依赖Git元数据。所有编程语言的自定义类、方法、函数、字段和变量名不超过16个字符，测试函数的`Test`前缀计入长度。
- 先写能观察到失败的Go行为测试并实际取得红灯，再写实现。测试验证输入、输出、退出状态、文件模式、摘要和宿主架构，不读取源码文本断言实现细节。
- Go测试经主仓`build/cwd-go.sh`绑定`TMPDIR`和`GOTMPDIR`，通用测试使用主仓`output/target/common/tmp/`，设备调用使用所属设备目标根。提交前执行三个模块的适用聚焦测试、`go vet`、`git diff --check`和适用宿主的实际安装验证。
- 不创建`.github/workflows/`，本仓不启用GitHub Actions。

## 版本与提交

- 本仓统一版本保存在根目录`version.go`，三个宿主共用，不在宿主目录另设版本文件。使用三段数字；普通修正递增补丁号，功能发布递增次版本并把补丁号归零。
- 版本文件只能在实现、测试、审查、远端同步和提交范围检查完成后修改，并且必须是该提交前最后编辑的文件。修改后立即提交并推送，不再编辑其它文件。
- 一个提交只发布一个工具链、一个安装能力或一个小修正。每项完成后立即推送`main`。
- Git作者与提交者必须是`feicong <fei_cong@hotmail.com>`。
- 使用AI代理时先核验RTK全局Codex配置与遥测关闭状态；项目Shell命令以`rtk`为入口，需要完整或机器输出时使用`rtk proxy`。
