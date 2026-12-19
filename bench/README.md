# ixgo 与 ixgo2 的基准测试

[首页对比表](../README.md#性能与体积) · [执行原始记录](results/frames.txt) · [体积原始记录](results/size.txt) · [SPX 构建记录](results/spx.tsv)

## 复现

在 ixgo2 根目录运行。下列命令将 ixgo 固定在本次测量的 [`a7944415`](https://github.com/goplus/ixgo/commit/a79444159e5bb1526677fce6f8d2c3b1bf38083e)。两个脚本在临时目录中替换依赖，保持主模块与兼容性测试模块的依赖文件不变。

```sh
work=$(mktemp -d)
git clone https://github.com/goplus/ixgo.git "$work/ixgo"
git -C "$work/ixgo" checkout --detach a79444159e5bb1526677fce6f8d2c3b1bf38083e
export IXGO_ROOT="$work/ixgo" GOTOOLCHAIN=local
COUNT=5 BENCHTIME=500ms ./bench/compare.sh > "$work/frames.txt"
./bench/size.sh > "$work/size.txt"
```

测试机使用 Intel Core i7-10700K、macOS amd64、Go 1.26.5 和 Node.js 26.5.0。Wasm 通过 Go 自带的 `go_js_wasm_exec` 运行。历史记录中的 ixgo2 包名已统一为当前模块路径，测量数据保持原样。

`compare.sh` 与 `size.sh` 都接受相对于调用目录的 `IXGO_ROOT`，也可直接指定本地 ixgo 模块的绝对路径。省略时使用[兼容性模块](ixgo/go.mod)固定的 ixgo v1.2.11。脚本自动选择对应的字节码导出接口，两个版本均测量默认模式与字节码分发模式。

## 执行与分配

[基准脚本](compare.sh) 为每个目标各编译一次测试程序，逐轮轮换三种实现的运行顺序。每个样本使用独立进程和 `GOMAXPROCS=1`，每项计时目标 500 ms。耗时与分配量均为五次测量的中位数。原始记录按平台、实现、轮次分组。Go 输出的 ns/op 除以 1,000 得到 µs/次，倍率用未取整的中位数计算。

| 实现 | 构建与调用方式 |
| --- | --- |
| [ixgo 默认](ixgo/baseline_test.go) | `EnableCachedReg` 和 `SupportMultipleInterp`，双向注册类型化直接调用适配器 |
| [ixgo 字节码](ixgo/dispatch_test.go) | 同上，增加 `instruction` 构建标签与 `EnableBytecodeDispatch`。`ixgo_main` 只在对照测试中选择新版导出接口 |
| [ixgo2](../benchmark_test.go) | 默认构建，使用 `Program.New`、`Instance.Bind` 与 `Func.Call` |

三种实现使用[相同源码和参考计算](workload/workload.go)，共用[计时与结果检查](workload/frames.go)。每个进程先运行 `TestFrames`，核对多组输入、连续 512 帧的坐标和返回值。两边均未启用可选递归记忆化。

| 负载 | 一次操作 |
| --- | --- |
| Source | 从内存编译 Numeric，创建实例，执行初始化，绑定并调用 `Frame(1)`，校验结果并释放句柄 |
| Reload | 从内存校验并链接预生成的 Numeric 镜像，其余步骤与 Source 相同。ixgo 默认模式没有该入口 |
| Tick | 持续更新一个精灵的位置和速度，处理边界反弹并向 Go 宿主写入坐标一次 |
| Numeric | 执行 1,024 次浮点位置更新和条件判断 |
| Host | 调用 Go 宿主 `sprite.Move` 1,024 次，宿主返回两数之和 |
| Composite/scalarMap、sliceMap | 遍历预热时填好的 1,024 条整数或切片记录 |
| Composite/records | 比较两个各含 16 个双字段结构体的数组 1,024 次 |
| Composite/arrayView | 通过切片写入一个数组字段，再比较两个含该字段的结构体 1,024 次 |

启动耗时不含进程启动、Wasm 实例化、文件读取和镜像生成。其余负载在计时前完成编译、初始化、绑定和预热。Tick 包含相同的参考计算和坐标检查。

### 各模式执行耗时

单位为 **µs/次**。首页按平台和负载选取 ixgo 两种模式中较短的耗时。镜像启动只与 ixgo 字节码模式对比，默认模式没有该入口。

| 负载 | 原生 ixgo 默认 | 原生 ixgo 字节码 | 原生 ixgo2 | Wasm ixgo 默认 | Wasm ixgo 字节码 | Wasm ixgo2 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 源码启动 | 141.30 | 196.03 | 74.40 | 854.94 | 1,313.84 | 467.94 |
| 镜像启动 | — | 76.07 | 10.12 | — | 344.70 | 58.49 |
| 单帧更新 | 0.799 | 0.625 | 0.218 | 3.45 | 2.62 | 0.654 |
| 数值循环 | 120.00 | 88.78 | 13.25 | 495.18 | 450.52 | 40.19 |
| 宿主调用 | 98.61 | 102.58 | 10.31 | 377.94 | 409.80 | 36.20 |
| 遍历整数 map | 246.10 | 296.06 | 73.55 | 1,034.64 | 1,244.96 | 319.69 |
| 遍历切片 map | 350.95 | 367.62 | 124.42 | 1,428.09 | 1,539.01 | 417.72 |
| 比较结构体数组 | 227.71 | 207.92 | 156.76 | 1,088.43 | 1,036.09 | 859.88 |
| 比较含数组的结构体 | 311.85 | 315.92 | 79.66 | 1,274.65 | 1,305.73 | 433.22 |

### 堆分配

下表的每个单元格为 **每次分配字节数 / 分配次数**，不代表进程峰值内存。

#### 原生

| 负载 | ixgo 默认 | ixgo 字节码 | ixgo2 |
| --- | ---: | ---: | ---: |
| 源码启动 | 57,029 / 936 | 94,692 / 1,158 | 35,694 / 473 |
| 镜像启动 | — | 84,623 / 442 | 11,240 / 48 |
| 单帧更新 | 280 / 20 | 151 / 3 | 0 / 0 |
| 数值循环 | 22,733 / 2,826 | 151 / 3 | 0 / 0 |
| 宿主调用 | 22,675 / 2,819 | 8,342 / 1,027 | 0 / 0 |
| 遍历整数 map | 105,857 / 6,023 | 90,503 / 4,103 | 128 / 1 |
| 遍历切片 map | 130,446 / 7,047 | 106,901 / 4,103 | 128 / 1 |
| 比较结构体数组 | 28,715 / 3,573 | 160 / 3 | 0 / 0 |
| 比较含数组的结构体 | 291,037 / 5,623 | 262,487 / 2,053 | 776 / 15 |

#### JS/Wasm

| 负载 | ixgo 默认 | ixgo 字节码 | ixgo2 |
| --- | ---: | ---: | ---: |
| 源码启动 | 58,810 / 967 | 96,473 / 1,189 | 35,694 / 473 |
| 镜像启动 | — | 85,871 / 449 | 11,240 / 48 |
| 单帧更新 | 280 / 20 | 152 / 3 | 0 / 0 |
| 数值循环 | 22,751 / 2,826 | 182 / 3 | 0 / 0 |
| 宿主调用 | 22,684 / 2,819 | 8,362 / 1,027 | 0 / 0 |
| 遍历整数 map | 105,904 / 6,023 | 90,588 / 4,103 | 128 / 1 |
| 遍历切片 map | 130,526 / 7,048 | 107,031 / 4,103 | 128 / 1 |
| 比较结构体数组 | 28,755 / 3,573 | 225 / 3 | 0 / 0 |
| 比较含数组的结构体 | 291,111 / 5,623 | 262,596 / 2,053 | 776 / 15 |

## 宿主与镜像体积

[构建脚本](size.sh) 使用同一工具链和 `-trimpath -ldflags="-s -w"` 分别构建[独立 Go 宿主](ixgo/size/)。宿主从外部读取 Numeric 源码或镜像，执行 `Frame(1024)` 并与 Go 参考结果比较。镜像在各自目标上由单独的生成程序写出。镜像宿主调用各自的公开加载接口，最终链接的依赖由 Go 构建工具决定。ixgo2 裁剪版仅在加载镜像时增加 `ixgo2_noreflect,ixgo2_nomemo`。

首页使用 MiB，1 MiB 为 1,048,576 字节。gzip 通过 `gzip -9n` 测量，不含文件名与时间戳。下表单列外置文件的原始字节数，镜像大小会随程序结构与调试信息变化。

| 文件 | 原生 | JS/Wasm |
| --- | ---: | ---: |
| Numeric 源码 | 178 | 178 |
| ixgo 镜像 | 1,350 | 1,345 |
| ixgo2 镜像 | 470 | 470 |

## SPX Web 构建

对比 [SPX dev `bc0d57c8`](https://github.com/goplus/spx/commit/bc0d57c8746a20376af1e301737f251ab3a3f707) 和[接入分支 `532f1779`](https://github.com/joeykchen/spx/commit/532f1779d0f04116542694b73e33ce8cb770f148)。前者依赖 ixgo v1.2.12，后者通过同级目录 `../ixgo2` 构建。两个版本均含在线编译与运行功能，AI 版还包含 Builder 扩展。此处统计独立的 `ispx.wasm`，未计入 Godot、JS 加载器和项目资源。

分别在上述两个 SPX 提交的仓库根目录执行以下命令。复现接入分支时，同级目录应使用模块路径迁移前的 [ixgo2 `563eb69`](https://github.com/joeykchen/ixgo2/commit/563eb694305277da9527c2a04714515f89bd1ad4)。构建标签与各自的 `cmd/ispx/build.sh` 一致，产物写入临时目录。

```sh
out=$(mktemp -d)
tags=
if grep -qE '/ixgo2[[:space:]]' go.mod; then tags=ixgo2_noreflect; fi
for module in cmd/ispx cmd/ispx/ai; do
    GOOS=js GOARCH=wasm GOWORK=off go -C "$module" build -mod=readonly \
        -tags="$tags" -trimpath -ldflags="-s -w" -o "$out/ispx.wasm" .
    echo "$module"
    wc -c < "$out/ispx.wasm"
    gzip -9nc "$out/ispx.wasm" | wc -c
done
```

## 功能对照

[Go 与 XGo 对照](parity/)检查脚本、宿主调用和字节码重载的结果。[上游回放](ixgo/upstream/)独立运行固定版本或本地检出目录的 ixgo 测试。两者都覆盖原生和 JS/Wasm，验收标准与性能基准分开维护。上游回放依赖对应版本的测试夹具及解释器 API，复测固定版前请清除性能对比使用的 `IXGO_ROOT`。

```sh
cd bench/ixgo
IXGO2_MATRIX=/tmp/native.json go test -count=1 -v -run '^TestGoCompatibility$' .
GOOS=js GOARCH=wasm IXGO2_MATRIX=/tmp/wasm.json go test -count=1 \
    -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" -v -run '^TestGoCompatibility$' .
```

[早期 Wasm 基准](results/wasm.txt)与 [SPX v4 示例实测](results/spxv4.txt)保留作历史记录，未参与本轮统计。[SPX v4 适配示例](../examples/spxv4/README.md)提供原始脚本的运行说明。
