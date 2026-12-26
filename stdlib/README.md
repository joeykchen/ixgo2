# 选择脚本可用的标准库

各包的 `Bindings()` 返回一份独立表。编译源码和重载字节码时提供相同的授权。下面的宿主只启用常用工具与 JSON v1。

```go
import (
    "maps"

    ixgo2 "github.com/joeykchen/ixgo2/runtime"
    "github.com/joeykchen/ixgo2/stdlib/common"
    "github.com/joeykchen/ixgo2/stdlib/jsonv1"
)

func bindings() ixgo2.Bindings {
    b := common.Bindings()
    maps.Copy(b, jsonv1.Bindings())
    return b
}
```

| 宿主导入 | 脚本可用的范围 |
|---|---|
| [xgolib](xgolib/bindings.json) | XGo 字符串、数值转换和字符串切片方法，以及 JSON 校验、正则匹配、排序和查找 |
| [common](common/bindings.json) | 文本与字节处理（strings、bytes、strconv、regexp、unicode、unicode/utf8）、泛型比较、集合与排序（cmp、slices、maps、sort）、路径处理（path、path/filepath、net/url）、编码（encoding/binary、base64、hex）、hash/crc32、math、math/bits 和 math/cmplx |
| [extended](extended/bindings.json) | bufio.Scanner、container/heap、container/list、container/ring、encoding/csv 读写、encoding/xml 数据编解码、flag 整数参数、math/big 整数及部分 Rat 和 Float 操作、math/rand、HTTP 纯函数、text/tabwriter 和 text/template 解析与执行。按需添加这组较大的原生依赖 |
| [jsonv1](jsonv1) | encoding/json 的编码、解码与格式化，含 RawMessage、Number、Encoder 和 Decoder 的常用操作。支持 UseNumber、Token、More、Buffered、InputOffset 和严格字段检查。脚本自定义 JSON 与文本方法受 VM 指令预算约束 |
| [json](json) | Go 1.27 的 encoding/json/v2 与 encoding/json/jsontext，含脚本注册的编解码回调 |
| [crypto](crypto) | SHA-224、SHA-256、HKDF 和 PBKDF2。构造器须返回已绑定的摘要实例。脚本回调受预算约束，原生操作同步完成 |
| [sql](sql) | database/sql 的 Null[T] 与 NullString 数据转换，支持标量、[]byte、any 和脚本定义的 Scanner、driver.Valuer。不连接数据库，暂未覆盖 time.Time 和任意自定义命名类型之间的转换 |

各包只提供上述功能的一部分。对象使用包内构造函数，如 `big.NewInt(0)`。XML 解码可写回带标签的脚本结构体。编码保留各顶层元素的脚本类型名，优先使用 XMLName 标签和 xml.Name 值。XML 和 JSON 数据转换范围由 `CallFrame.WithNative` 决定。通用解释器不依赖这些可选包，宿主可单独选择，也可用 [ixgo2gen](../cmd/ixgo2gen/README.md) 生成更精简的清单。XGo 项目还要在类型归档中加入所需导入路径。

`ixgo2gen -host -xgolib` 从 [imports.go](xgolib/imports/imports.go) 读取直接导入的包，把类型写入框架的归档。运行时每个宿主单独合并绑定表。若修改了共享函数，在 [basic](internal/basic/bindings.json) 中维护一次即可，`common` 和 `xgolib` 都会复用它们。

扩展绑定的 `flag.Int` 和 `flag.Parse` 只读取脚本的 `os.Args`，帮助和错误写入脚本的 `os.Stderr`。解析失败只退出脚本。`big.Float.SetPrec` 的精度上限为 4,194,304 位。

修改清单后，在仓库根目录执行以下命令。`common` 和 `extended` 各自的 `_script` 文件是嵌入的 Go 脚本。泛型集合操作和注册的比较函数保留在脚本执行路径中。

```sh
go generate ./stdlib/...
go test -count=1 -tags ixgo2_noreflect ./stdlib/...
```
