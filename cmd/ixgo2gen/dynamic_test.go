package main

import (
	"fmt"
	"go/types"
	"slices"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/xgofront"
)

func generateDynamic(pkg *types.Package, target, root, work, prefix string) ([]byte, error) {
	hooks, err := parseClassHooks(prefix)
	if err != nil {
		return nil, err
	}
	c, err := newClassExport(pkg, root, work, hooks)
	if err != nil {
		return nil, err
	}
	return c.generateDynamic(pkg, target)
}

func TestDynamicOptionalHooks(t *testing.T) {
	pkg := checkPackage(t, "example.org/schedule", `package schedule
type Project struct{}
type Work struct{}
func XGot_Project_Main(p interface{MainEntry()}, steps ...interface{Main()})
`, nil)
	for _, prefix := range []string{"", "-", "EX"} {
		src, err := generateDynamic(pkg, "dynschedule", "Project", "Work", prefix)
		if err != nil {
			t.Fatal(err)
		}
		code := string(src)
		switch prefix {
		case "":
			wantSource(t, code, "XGoClassName()", "XGoFieldPtr(", "XGoSetGroup(")
		case "EX":
			wantSource(t, code, "EXClassName()", "EXCloneMain(", "EXFieldPtr(", "EXGroupClass(", "EXSetGroup(")
			rejectSource(t, code, "XGoClassName(", "XGoCloneMain(", "XGoFieldPtr(", "XGoGroupClass(", "XGoSetGroup(")
		}
		wantSource(t, code, "func Model() dynamic.ClassModel", "Lookup:", "Register:")
		rejectSource(t, code, "func Register(", "func Lookup(", "func BindGroup(", "InstallClasses", "ixgo2/runtime", "p.Entry", ".Bind", ".Lookup", "Data any")
		wantSource(t, code, "dynamic.Run(p.data)", "dynamic.Run(w.data)", "func (p *Project) IXGoScriptObject() any", "func (w *WorkItem) IXGoScriptObject() any")
		if !strings.Contains(code, "type WorkItem struct") || !strings.Contains(code, "framework.XGot_Project_Main(p, p.order...)") {
			t.Fatalf("anonymous wrapper collides with the framework base: %s", code)
		}
		for _, hook := range []string{"ClassName(", "CloneMain(", "FieldPtr(", "GroupClass(", "SetGroup(", "Group:", "dynamic.FieldPtr(", "parent.Fork("} {
			if strings.Contains(code, hook) != (prefix != "-") {
				t.Errorf("prefix %q produced unexpected %q hook selection", prefix, hook)
			}
		}
	}
}

func TestClassHookSelection(t *testing.T) {
	pkg := checkPackage(t, "example.org/mail", `package mail
type Queue struct{}
type Letter struct{}
type Message interface{ Main() }
func XGot_Queue_Main(p interface{ MainEntry() }, letters ...Message)
`, nil)
	for _, option := range []string{"lower:name", "-:fields", "Ops:", "Ops:fields,", "Ops:groups,groups", "Ops:other"} {
		if _, err := parseClassHooks(option); err == nil || !strings.Contains(err.Error(), "-classhooks") {
			t.Errorf("accepted invalid option %q: %v", option, err)
		}
	}
	contracts := make(map[string]string)
	for mask := range 16 {
		var keys []string
		for bit, key := range []string{"name", "fields", "clone", "groups"} {
			if mask&(1<<bit) != 0 {
				keys = append(keys, key)
			}
		}
		opt := "-"
		if len(keys) != 0 {
			opt = "Ops:" + strings.Join(keys, ",")
		}
		t.Run(opt, func(t *testing.T) {
			hooks, err := parseClassHooks(opt)
			if err != nil {
				t.Fatal(err)
			}
			c, err := newClassExport(pkg, "Queue", "Letter", hooks)
			if err != nil {
				t.Fatal(err)
			}
			src, err := c.generateDynamic(pkg, "letters")
			if err != nil {
				t.Fatal(err)
			}
			for key, methods := range map[string][]string{
				"name":   {"OpsClassName"},
				"fields": {"OpsFieldPtr", "dynamic.FieldPtr"},
				"clone":  {"OpsCloneMain", "parent.Fork"},
				"groups": {"OpsGroupClass", "OpsSetGroup", "Group:", "groups.Declare", "dynamic.Groups"},
			} {
				for _, method := range methods {
					if strings.Contains(string(src), method) != slices.Contains(keys, key) {
						t.Errorf("wrong selection for %s", method)
					}
				}
			}
			m := newManifest("host", packageBindings{Path: pkg.Path()})
			c.importPath = pkg.Path() + "/letters"
			m.classes, m.archive = c, "api.zip"

			if err := c.prepare(&m, pkg, &m.Bindings[0]); err != nil {
				t.Fatal(err)
			}
			l := c.lifecycle
			groups := l.Fields != nil && !l.Fields.SkipGroups
			fields := l.Fields != nil && !l.Fields.SkipScalars
			if (l.CloneFlag != "") != slices.Contains(keys, "clone") || fields != slices.Contains(keys, "fields") || groups != slices.Contains(keys, "groups") {
				t.Fatalf("wrong lifecycle: %+v", l)
			}
			bindings, err := m.generateBindings(xgofront.Packages{pkg.Path(): pkg}, nil)
			if err != nil {
				t.Fatal(err)
			}
			id := generatedContract(t, bindings, pkg.Path()+".XGot_Queue_Main")
			if prev, ok := contracts[id]; ok {
				t.Errorf("launcher contract matches %q", prev)
			}
			contracts[id] = opt
		})
	}
}

func TestClassHookInference(t *testing.T) {
	const framework = `package jobs
type Plan struct{}
type Base struct{}
type Label = string
type Jobs = []Task
type Details interface{ JobClassName() Label }
type Task interface{ Main(); %s }
type Project interface{ MainEntry(); %s }
type Path string
func (*Plan) FileGroupClass(Path) string
func (*Base) NativeClassName() string
func XGot_Plan_Main(p Project, jobs ...Task)
`
	for _, tc := range []struct{ name, project, work, want string }{
		{"embedded and aliases", "JobSetGroup(Label, Jobs)", "Details; JobCloneMain(Task)", "Job:name,clone,groups"},
		{"read group", "JobGroupClass(string) string", "", "Job:groups"},
		{"work fields", "", "JobFieldPtr(Label) interface{}", "Job:fields"},
		{"project fields", "JobFieldPtr(string) any", "", "Job:fields"},
		{"native and near match", "FileGroupClass(Path) string", "NativeClassName() string; JobCloneMain(Task)", "Job:clone"},
		{"optional", "", "", "XGo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pkg := checkPackage(t, "example.org/jobs", fmt.Sprintf(framework, tc.work, tc.project), nil)
			auto, err := generateDynamic(pkg, "dynjobs", "Plan", "Base", "")
			if err != nil {
				t.Fatal(err)
			}
			explicit, err := generateDynamic(pkg, "dynjobs", "Plan", "Base", tc.want)
			if err != nil || string(auto) != string(explicit) {
				t.Fatalf("expected the same adapters as -classhooks=%s, got %v", tc.want, err)
			}
		})
	}
	pkg := checkPackage(t, "example.org/jobs", fmt.Sprintf(framework, "JobClassName() string", "AppGroupClass(string) string"), nil)
	if _, err := newClassExport(pkg, "Plan", "Base", nil); err == nil || !strings.Contains(err.Error(), "jobs.XGot_Plan_Main") {
		t.Fatalf("conflicting prefixes: %v", err)
	}
	hooks, err := parseClassHooks("App")
	if err != nil {
		t.Fatal(err)
	}
	if c, err := newClassExport(pkg, "Plan", "Base", hooks); err != nil || c.hooks != *hooks {
		t.Fatalf("explicit hooks lost precedence: %v", err)
	}
}

func TestInferredHooksKeepNativeMethods(t *testing.T) {
	const framework = `package jobs
type Plan struct{}
type Base struct{}
type Task interface { Main(); JobFieldPtr(string) any }
type Project interface {
	MainEntry()
	JobGroupClass(string) string
	JobSetGroup(string, []Task)
	JobFieldPtr(string) any
}
func XGot_Plan_Main(p Project, jobs ...Task)
`
	for _, tc := range []struct{ base, sig, generated string }{
		{"Plan", "JobFieldPtr(string) any", "func (p *Plan) JobFieldPtr("},
		{"Base", "JobFieldPtr(string) any", "func (w *Task) JobFieldPtr("},
		{"Plan", "JobGroupClass(string) string", "func (p *Plan) JobGroupClass("},
		{"Plan", "JobSetGroup(string, []Task)", "func (p *Plan) JobSetGroup("},
	} {
		t.Run(tc.generated, func(t *testing.T) {
			pkg := checkPackage(t, "example.org/jobs", framework+"func (*"+tc.base+") "+tc.sig+"\n", nil)
			auto, err := generateDynamic(pkg, "classes", "Plan", "Base", "")
			if err != nil {
				t.Fatal(err)
			}
			rejectSource(t, string(auto), tc.generated)
			explicit, err := generateDynamic(pkg, "classes", "Plan", "Base", "Job:groups,fields")
			if err != nil {
				t.Fatal(err)
			}
			wantSource(t, string(explicit), tc.generated)
		})
	}

	pkg := checkPackage(t, "example.org/jobs", `package jobs
type Plan struct{}
type Base struct{}
type Task interface{Main()}
func (*Base) XGoClassName() string
func (*Plan) XGoFieldPtr(string) any
func XGot_Plan_Main(p any, jobs ...Task)
`, nil)
	src, err := generateDynamic(pkg, "classes", "Plan", "Base", "")
	if err != nil {
		t.Fatal(err)
	}
	rejectSource(t, string(src), "XGoClassName(", "func (p *Plan) XGoFieldPtr(")
	wantSource(t, string(src), "XGoCloneMain(", "func (w *Task) XGoFieldPtr(", "XGoSetGroup(")
}

func TestClassHelperNames(t *testing.T) {
	for _, name := range []string{"BindGroup", "Lookup", "Register", "Model", "Instance", "Peer", "New"} {
		pkg := checkPackage(t, "example.org/jobs", fmt.Sprintf(`package jobs
type Plan struct{}
type Task struct{}
type %s interface{ Main() }
func XGot_Plan_Main(p any, jobs ...%s)
`, name, name), nil)
		src, err := generateDynamic(pkg, "dynjobs", "Plan", "Task", "")
		if err != nil {
			t.Fatal(name, err)
		}
		model, newProject := "Model", "New"
		switch name {
		case model:
			model += "_"
		case newProject:
			newProject += "_"
		}
		wantSource(t, string(src), "type "+name+" struct", "func "+model+"() dynamic.ClassModel", "func "+newProject+"(")
		rejectSource(t, string(src), "func Peer(", "type Instance =")
	}
}

func TestNativeStorageNames(t *testing.T) {
	for _, pair := range [][2]string{
		{"Data", "Class"}, {"Class", "Data"}, {"Jobs", "Base"},
		{"Original", "Base"}, {"NewWork", "Base"}, {"Group", "Base"}, {"Plan", "Owner"},
	} {
		root, base := pair[0], pair[1]
		pkg := checkPackage(t, "example.org/jobs", fmt.Sprintf(`package jobs
type %[1]s struct{}
type %[2]s struct{}
type Job interface{ Main() }
func XGot_%[1]s_Main(p interface{ MainEntry() }, jobs ...Job)
`, root, base), nil)
		if _, err := generateDynamic(pkg, "classes", root, base, ""); err != nil {
			t.Errorf("%s/%s: %v", root, base, err)
		}
	}
	pkg := checkPackage(t, "example.org/jobs", `package jobs
type Plan struct{}
type Base struct{}
type Job interface{ Main(); Plan() int; Owner() int }
func (*Base) Plan() int
func (*Base) Owner() int
func (*Base) Owner_() int
func (*Plan) Original() int
func (*Plan) NewWork() int
func (*Plan) Group() int
func XGot_Plan_Main(p interface{ Original() int; NewWork() int; Group() int }, jobs ...Job)
`, nil)
	src, err := generateDynamic(pkg, "classes", "Plan", "Base", "")
	if err != nil {
		t.Fatal(err)
	}
	wantSource(t, string(src), "Original_(", "NewWork_(", "Group_(", "Owner__() *Plan")
}

func TestClassHookContractOrder(t *testing.T) {
	contract := func(option string) string {
		t.Helper()
		h, err := parseClassHooks(option)
		if err != nil {
			t.Fatal(err)
		}
		return h.mountContract()
	}
	if contract(":name,clone") != contract("XGo:clone,name") || contract("Job:name,clone") == contract("XGo:name,clone") {
		t.Fatal("partial contracts depend on spelling or lost their prefix")
	}
	if contract("Job") != contract("Job:name,fields,clone,groups") {
		t.Fatal("equivalent hook sets differ")
	}
	if contract("-") == contract("XGo") || contract("XGo") == contract("Job") {
		t.Fatal("full hooks lost the prefix or matched a host without hooks")
	}
}

func TestDynamicEntryInterfaces(t *testing.T) {
	const framework = `package jobs
type Plan struct{}
func (*Plan) open()
func (*Plan) Data() int
type TaskBase struct{}
func (*TaskBase) Assign(int)
func (*TaskBase) Class() string
type Task interface{ Main(); %s }
func XGot_Plan_Main(p interface{ MainEntry(); %s }, tasks ...Task)
`
	for _, tc := range []struct{ name, project, work, hooks, bad string }{
		{"embedded", "open()", "Assign(int)", "", ""},
		{"custom hooks", "OpsSetGroup(string, []Task)", "OpsCloneMain(Task)", "Ops", ""},
		{"missing project method", "Start()", "", "", "Start"},
		{"missing work method", "", "Execute()", "", "Execute"},
		{"wrong signature", "", "Assign(string)", "", "Assign"},
		{"promoted storage names", "Data() int", "Class() string", "", ""},
		{"missing disabled hook", "", "XGoClassName() string", "-", "XGoClassName"},
		{"variadic group", "JobSetGroup(string, ...Task)", "", "", "JobSetGroup"},
		{"wrong group type", "XGoSetGroup(string, []any)", "", "", "XGoSetGroup"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pkg := checkPackage(t, "example.org/jobs", fmt.Sprintf(framework, tc.work, tc.project), nil)
			_, err := generateDynamic(pkg, "dynjobs", "Plan", "TaskBase", tc.hooks)
			if tc.bad == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.bad) || !strings.Contains(err.Error(), "XGot_Plan_Main") {
				t.Fatalf("expected entry error mentioning %s, got %v", tc.bad, err)
			}
		})
	}
}

func TestInvalidDynamicFramework(t *testing.T) {
	const decl = `package jobs
type Plan struct{}
type Job interface{ Main() }
type BadJob interface{ Main(int) }
type BadPlan interface{ MainEntry() error }
type Task struct{}
type XGoCloneMain struct{}
type XGoFieldPtr struct{}
type IXGoScriptObject struct{}
type Main struct{}
type Param[T any] struct{}
`
	for _, tc := range []struct{ base, params string }{
		{"Task", "p interface{MainEntry()}"},
		{"Task", "p *Plan, jobs ...Job"},
		{"Task", "p any, jobs ...Task"},
		{"Task", "p any, jobs ...interface{Main(int)}"},
		{"Task", "p any, jobs ...BadJob"},
		{"Task", "p BadPlan, jobs ...Job"},
		{"Task", "p interface{Main(int)}, jobs ...Job"},
		{"XGoCloneMain", "p any, jobs ...Job"},
		{"XGoFieldPtr", "p any, jobs ...Job"},
		{"IXGoScriptObject", "p any, jobs ...Job"},
		{"Main", "p any, jobs ...Job"},
		{"Plan", "p any, jobs ...Job"},
		{"Job", "p any, jobs ...Job"},
		{"Param", "p any, jobs ...Job"},
		{"Missing", "p any, jobs ...Job"},
	} {
		pkg := checkPackage(t, "example.org/jobs", decl+"func XGot_Plan_Main("+tc.params+")", nil)
		if _, err := generateDynamic(pkg, "dynjobs", "Plan", tc.base, ""); err == nil {
			t.Errorf("accepted incompatible base %s and entry (%s)", tc.base, tc.params)
		}
	}
}

func TestClassSourceHandles(t *testing.T) {
	const path = "example.org/library"
	pkg := checkPackage(t, path, `package library
type Shelf struct{}
type Book struct{}
type Owner interface{ catalog() }
type Author interface{ write() }
func (*Shelf) catalog()
func (*Book) write()
type Caption interface{ Text() string }
type Label struct{}
func (*Label) Text() string
func (*Label) Delete()
type Alias = Label
type Generic[T any] struct{}
func (*Generic[T]) Text() string
func Find(Owner, string) Caption
func Print(Author)
type Unrelated interface{ watch() }
func Watch(Unrelated) Caption
func Echo(Caption) Caption
type Item interface{ Code() int }
type First struct{}
type Second struct{}
func (*First) Code() int
func (*Second) Code() int
func Choose(Owner) Item
type Bad interface{ Load(chan bool) }
type Broken struct{}
func (*Broken) Load(chan bool)
func Open(Owner) Bad
func Send(Owner, chan int)
func GenericLookup[T any](Owner) Caption { return nil }
`, nil)
	c := classExport{root: "Shelf", base: "Book"}
	group := packageBindings{Path: path, Auto: true}
	if err := c.inferHandles(pkg, &group, []string{"Watch", "Echo", "Choose", "Open", "Send", "GenericLookup"}); err != nil {
		t.Fatal(err)
	}
	if len(group.Handles)+len(group.Objects) != 0 {
		t.Fatal("partial or ambiguous grant", group)
	}
	for _, exclude := range []string{"Fin*", "Owner", "Caption", "Label"} {
		restricted := packageBindings{Exclude: []string{exclude}}
		if err := c.inferHandles(pkg, &restricted, []string{"Find"}); err != nil {
			t.Fatal(err)
		}
		if len(restricted.Handles)+len(restricted.Objects) != 0 {
			t.Fatal("overrode exclusion", exclude, restricted)
		}
	}
	special := packageBindings{Effects: map[string]string{"Find": "pure"}, NativeArgs: []string{"Print"}}
	if err := c.inferHandles(pkg, &special, []string{"Find", "Print"}); err != nil {
		t.Fatal(err)
	}
	if len(special.Handles)+len(special.Objects) != 0 {
		t.Fatal("inferred handles for intrinsic or native arguments", special)
	}
	restricted := packageBindings{Names: []string{"Print"}}
	if err := c.inferHandles(pkg, &restricted, []string{"Find", "Print"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(restricted.Handles, []string{"Author"}) || len(restricted.Objects) != 0 {
		t.Fatal("ignored function grants", restricted)
	}
	if err := c.inferHandles(pkg, &group, []string{"Find", "Print", "Find"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(group.Handles, []string{"Owner", "Caption", "Author"}) || len(group.Objects) != 1 || group.Objects["Label"].Interface != "Caption" {
		t.Fatal(group)
	}
	m := newManifest("host", group)
	code, err := m.generateBindings(xgofront.Packages{path: pkg}, nil)
	if err != nil {
		t.Fatal(err)
	}
	src := string(code)
	if !strings.Contains(src, "XgoFind") || !strings.Contains(src, "XgoPrint") || !strings.Contains(src, "XgoLabelText") || strings.Contains(src, "XgoLabelDelete") {
		t.Fatal(src)
	}
}

func TestClassResolversFollowBindings(t *testing.T) {
	const path = "example.org/jobs"
	pkg := checkPackage(t, path, `package jobs
type Plan struct{}
type Base struct{}
func (*Base) Record(n int)
type Task interface{ Main() }
func XGot_Plan_Main(p interface{MainEntry()}, jobs ...Task)
`, nil)
	c, err := newClassExport(pkg, "Plan", "Base", nil)
	if err != nil {
		t.Fatal(err)
	}
	c.importPath = path + "/classes"
	m := newManifest("host", packageBindings{Path: path})
	m.classes = c
	if err := c.prepare(&m, pkg, &m.Bindings[0]); err != nil {
		t.Fatal(err)
	}
	imp := testIndex(xgofront.Packages{path: pkg})
	for _, archive := range []string{"", "api.zip"} {
		m.archive = archive
		g := newGenerator()
		src, err := g.generateBindings(m, imp, nil)
		if err != nil {
			t.Fatal(err)
		}
		wantSource(t, string(src), "func resolveWork(", "BindCommandArg(resolveWork,")
		rejectSource(t, string(src), "func resolveProject(", "func resolvePeer(")

		g = newGenerator()
		g.image.Hosts = map[string]bool{path + ".XGot_Plan_Main": true}
		src, err = g.generateBindings(m, imp, nil)
		if err != nil {
			t.Fatal(err)
		}
		wantSource(t, string(src), "BindClasses(classes.Model())", "_ \"example.org/jobs\"")
		rejectSource(t, string(src), "func resolve", "XgoBaseRecord")
	}
}

func TestClassCallbackInterfaces(t *testing.T) {
	const path = "example.org/jobs"
	pkg := checkPackage(t, path, `package jobs
type Plan struct{}
type Task struct{}
type Started interface { Start(func()) }
type Finished interface { Start(func()); Finish(func()) }
type Updates interface { Update(func()); Refresh(func()) }
type Job interface { Updates; Started; Finished; Main(); Run(func()) }
func (*Plan) Start(func())
func (*Plan) Finish(func())
func (*Plan) Update(func())
func (*Plan) Refresh(func())
func (*Task) Start(func())
func (*Task) Finish(func())
func (*Task) Update(func())
func (*Task) Refresh(func())
func (*Task) Run(func())
func XGot_Plan_Main(p interface{MainEntry()}, jobs ...Job)
`, nil)
	generate := func(objects map[string]objectBinding) string {
		t.Helper()
		c, err := newClassExport(pkg, "Plan", "Task", nil)
		if err != nil {
			t.Fatal(err)
		}
		m := newManifest("host", packageBindings{Path: path, Objects: objects})
		if err := c.prepare(&m, pkg, &m.Bindings[0]); err != nil {
			t.Fatal(err)
		}
		c.importPath = path + "/dynjobs"
		m.classes = c

		src, err := m.generateBindings(xgofront.Packages{path: pkg}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return string(src)
	}
	src := generate(map[string]objectBinding{
		"Updates": {ScriptType: "custom", Methods: []string{"Update"}, Symbols: map[string]string{"Update": "Watch"}},
		"Job":     {ScriptType: "Task", Methods: []string{"Run"}, Symbols: map[string]string{"Run": "Launch"}},
	})
	wantSource(t, src, "XgoStartedStart", "XgoFinishedFinish", "func (p *custom) Update", "Watch(", "Launch(p.XgoNative(")
	rejectSource(t, src, "XgoFinishedStart", "XgoUpdatesUpdate", "XgoPlanStart", "XgoJobFinish", "XgoJobRun")

	src = generate(map[string]objectBinding{
		"Updates": {ScriptType: "Task", Methods: []string{"Up*"}, Symbols: map[string]string{"Update": "Watch"}},
	})
	wantSource(t, src, "XgoStartedStart", "XgoFinishedFinish", "Watch(p.XgoNative(", "XgoJobRefresh", "XgoJobRun")
	rejectSource(t, src, "XgoFinishedStart", "XgoUpdatesUpdate", "XgoJobUpdate",
		"func (p *Task) Run(", "func (p *classCallbacks) Finish(")
}
