// Package imports lists the types available to XGo hosts. ixgo2gen reads
// these direct imports with go list. Hosts link xgolib's adapters separately.
package imports

import (
	_ "bytes"
	_ "encoding/json"
	_ "fmt"
	_ "math"
	_ "math/big"
	_ "math/rand"
	_ "os"
	_ "reflect"
	_ "regexp"
	_ "sort"
	_ "strconv"
	_ "strings"

	_ "github.com/qiniu/x/errors"
	_ "github.com/qiniu/x/osx"
	_ "github.com/qiniu/x/stringslice"
	_ "github.com/qiniu/x/stringutil"
	_ "github.com/qiniu/x/xgo"
	_ "github.com/qiniu/x/xgo/ng"
)
