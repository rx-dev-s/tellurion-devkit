# Go 可判定坏味道清单

每条坏味道都有固定编号（S1–S16），报告里直接引用编号。判据优先用工具输出，工具看不到的用「可观察后果 + 代码证据」。

先看总表，再按编号查细节。

| ID | 坏味道 | 首选检测 | 默认级别 |
|---|---|---|---|
| S1 | 过长函数 | 行数 > 60；`gocyclo` > 15 | P1/P2 |
| S2 | 深嵌套 / 箭头代码 | 嵌套 > 3 层；`if err != nil` 后仍有大段逻辑 | P1 |
| S3 | 重复代码 | `dupl -threshold 100`；≥ 3 处同构块 | P1/P2 |
| S4 | 死代码 / 无效分支 | `deadcode`（main）、`ineffassign`、人工不可达分析 | P0 |
| S5 | 命名问题 | 人工 + `grep`（`Get` 前缀、`this`、stutter） | P1 |
| S6 | 参数过多 / bool 参数 | 参数 > 4 个 | P1/P2 |
| S7 | 错误处理问题 | `errcheck`、`grep`（`_ =`、大写错误串、`panic`） | P1 |
| S8 | 注释问题 | 人工；`grep`（TODO/FIXME、注释掉的代码） | P0/P1 |
| S9 | 过早抽象 | 人工：单实现接口、单调用点工厂 | P2/P3 |
| S10 | 包级可变状态 / init | 人工 + `grep`（`^var .*=`、`func init`） | P2/P3 |
| S11 | 接收者不一致 | 人工：同类型混用值与指针接收者 | P1 |
| S12 | 切片/map 别名与 nil 语义 | 人工：返回内部切片、nil 与 empty 混用 | P1/P2 |
| S13 | goroutine / 资源泄漏 | 人工 + `go vet`、`goleak`（若已引入） | P1/P3 |
| S14 | 测试坏味道 | 人工：sleep、顺序依赖、断言过弱 | P1/P2 |
| S15 | 魔法字面量 | 人工：同一字面量 ≥ 3 处 | P2 |
| S16 | 布尔表达式难读 | 人工：`!(a > b)`、`== true` | P1 |

---

## S1 过长函数

**判据**：函数体 > 60 行，或 `gocyclo` > 15，或需要滚动才能看完一个函数的「前提—动作—收尾」。

**Before**

```go
func (s *Service) Apply(ctx context.Context, req Request) (Result, error) {
	// 60 行参数校验
	// 40 行取数、计算、写库
	// 20 行组装响应和日志
}
```

**After**

```go
func (s *Service) Apply(ctx context.Context, req Request) (Result, error) {
	if err := req.validate(); err != nil {
		return Result{}, err
	}
	state, err := s.load(ctx, req.ID)
	if err != nil {
		return Result{}, fmt.Errorf("load state %s: %w", req.ID, err)
	}
	next := state.apply(req.Delta)
	if err := s.store.Save(ctx, next); err != nil {
		return Result{}, fmt.Errorf("save state %s: %w", req.ID, err)
	}
	return next.Result(), nil
}
```

**不该改**

- 长但线性的协议解析 / 状态机：拆开会让状态转移顺序不可见。
- 生成代码、表驱动的大 `switch`（数据本来就是长的）。
- 拆完只是把参数列表复制五遍、没有降低理解成本——那不是重构。
- 热路径里的内联计算：先 `benchstat`，确认无退化再拆。

**验证**：`go test ./<pkg> -count=1`；`gocyclo` 前后对比；diff 只搬代码不改逻辑。

---

## S2 深嵌套 / 箭头代码

**判据**：`if` / `for` / `switch` 嵌套 > 3 层；错误分支缩进后主流程被推到右侧。

**Before**

```go
func Load(path string) (*Config, error) {
	if path != "" {
		data, err := os.ReadFile(path)
		if err == nil {
			var cfg Config
			if err := json.Unmarshal(data, &cfg); err == nil {
				if cfg.Valid() {
					return &cfg, nil
				} else {
					return nil, ErrInvalidConfig
				}
			} else {
				return nil, err
			}
		} else {
			return nil, err
		}
	}
	return nil, ErrNoPath
}
```

**After**

```go
func Load(path string) (*Config, error) {
	if path == "" {
		return nil, ErrNoPath
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("decode config %s: %w", path, err)
	}
	if !cfg.Valid() {
		return nil, ErrInvalidConfig
	}
	return &cfg, nil
}
```

**不该改**

- 嵌套正好对应嵌套的数据结构或协议层级，扁平化会丢层次。
- 循环内的 `continue` 已经承担了 guard clause 的作用，再拆反而多一层函数。
- 错误信息依赖所在分支的上下文，抽走会丢上下文。

**验证**：错误路径的单元测试逐条覆盖；`go vet`；确认错误文本未变（除非本项就是错误文本治理）。

---

## S3 重复代码

**判据**：`dupl` 命中；或 ≥ 3 处结构相同、只有字面量/字段不同的代码块；或修一处必须记得修另外几处。

**Before**

```go
func (c *Client) GetUser(ctx context.Context, id string) (*User, error) {
	resp, err := c.get(ctx, "/users/"+id)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out User
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetTeam(ctx context.Context, id string) (*Team, error) {
	resp, err := c.get(ctx, "/teams/"+id)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out Team
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return &out, nil
}
```

**After**

```go
func getJSON[T any](ctx context.Context, c *Client, path string) (*T, error) {
	resp, err := c.get(ctx, path)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out T
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	return &out, nil
}

func (c *Client) GetUser(ctx context.Context, id string) (*User, error) {
	return getJSON[User](ctx, c, "/users/"+id)
}

func (c *Client) GetTeam(ctx context.Context, id string) (*Team, error) {
	return getJSON[Team](ctx, c, "/teams/"+id)
}
```

**不该改**

- 测试用例：显式重复的输入/期望比抽象更好读，改测试抽象会掩盖失败点。
- 只有 2 处、且未来很可能分叉（错误处理或字段映射会不同）。
- 重复的是「错误消息」而非逻辑：合并会把不同上下文压成一句模糊的话。
- 泛型会增加类型约束复杂度，而收益只是省 5 行。

**验证**：`go test ./<pkg> -run <相关测试>`；确认两处调用方的错误文本、日志字段、返回值形状不变。

---

## S4 死代码 / 无效分支

**判据**：`deadcode` 命中 main 包；`ineffassign` 命中；自赋值；归一化之后永远为真的条件；被注释掉的整段代码。

**Before**

```go
if host == "" {
	host = "localhost"
}
if port == "" {
	port = ""              // 自赋值，永远无效果
}
// 上一段已保证 host 非空，这里的 host == "" 永远不成立
if host == "" || !validHost(host) {
	return ErrInvalidAddress
}
```

**After**

```go
if host == "" {
	host = "localhost"
}
if !validHost(host) {
	return ErrInvalidAddress
}
```

**不该改**

- 公开入口的参数校验：即使内部调用方已经校验过，边界仍要保留（防御的是未来调用方）。
- 平台条件编译里的兜底分支：当前平台不可达，但另一平台可达。
- 为兼容旧版本保留的序列化分支：先确认没有历史数据，再删。
- `//nolint` 附近的代码：先读原因，不要直接删。

**验证**：删除后 `go test ./...`；`staticcheck` 不新增告警；若是公开入口，补一条非法输入测试证明校验仍在。

---

## S5 命名问题

**判据**：`Get` 前缀、包名重复（stutter）、`this`/`self` 接收者、无意义缩写、单字母变量作用域过大、initialism 大小写错误（`Url`、`Id`、`Http`）。

**Before**

```go
func (this *UserService) GetUserID() string { return this.userId }
func (s *Server) ServeHTTPUrl(u string) {}
type HTTPClient struct{ ... } // 包 http 里再叫 HTTPClient 就 stutter
```

**After**

```go
func (s *UserService) UserID() string { return s.userID }
func (s *Server) ServeURL(u string) {}
type Client struct{ ... } // 调用方写作 http.Client
```

**不该改**

- 导出符号改名 = 破坏公开 API；除非本次任务明确允许，否则只报告。
- 领域缩写（`ID`、`URL`、`HTTP`、`TTL`）本身是正确写法，不要改成全拼。
- 生成代码、协议字段、JSON tag 对应的名字。
- 已有调用方大量使用的名字：先加别名过渡，再单独立项删除（且需裁决）。

**验证**：`go build ./...`；`go doc` 对比导出面；`grep` 确认无旧名残留。

---

## S6 参数过多 / bool 参数

**判据**：参数 > 4 个；连续两个以上 bool；调用点出现 `do(x, true, false)` 这种需要看签名才懂的实参。

**Before**

```go
func NewClient(baseURL string, timeout time.Duration, retries int, debug bool, insecure bool) *Client
```

**After**

```go
type ClientOptions struct {
	BaseURL  string
	Timeout  time.Duration
	Retries  int
	Debug    bool
	Insecure bool
}

func NewClient(opts ClientOptions) *Client
```

**不该改**

- 只有 2–3 个参数、且每个都必填：options struct 只会增加噪音。
- 单一调用点、参数就是紧邻的局部变量：拆 struct 没有收益。
- 需要保持零值可用、又不想引入指针/默认值语义的简单构造函数。
- 公开 API 的参数形状：改动是 breaking，先报告。

**验证**：`go test ./<pkg>`；调用点全部编译通过；零值行为与默认值保持不变（补一条零值测试）。

---

## S7 错误处理问题

**判据**：忽略 `err`；`if err != nil { log; return nil }`（既吞错又打日志）；同一个错误既包装又打印；错误字符串首字母大写或带句号；库代码 `panic`；用 `-1`/`nil` 表示错误（in-band error）。

**Before**

```go
func Save(path string, v any) error {
	data, _ := json.Marshal(v)                 // 吞错
	if err := os.WriteFile(path, data, 0o644); err != nil {
		log.Printf("save failed: %v", err)     // 只打日志，调用方拿到 nil
		return nil
	}
	return nil
}

var ErrNotFound = errors.New("Not found.")     // 大写 + 句号
```

**After**

```go
func Save(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode %s: %w", path, err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

var ErrNotFound = errors.New("not found")
```

**不该改**

- `MustXxx` 构造器：用于编译期常量/包级初始化，panic 是契约的一部分，但必须有 doc comment。
- 真正不可恢复的程序员错误（内部不变量被破坏）：可以 panic，但要在包文档写清边界。
- 日志与错误二选一：如果调用链上层统一记日志，下层只返回错误，不要为了「有日志」再加一条。
- 错误文本是公开契约（HTTP 响应、SDK）：改文案属于行为变更。

**验证**：`go vet`；`errcheck ./...`（若可用）；针对每个错误分支断言 `errors.Is/As`；确认错误链仍可用 `%w` 解开。

---

## S8 注释问题

**判据**：注释复述代码；注释与代码不一致；整段被注释掉的代码；导出符号缺 doc comment；`TODO` 没有负责人或 issue。

**Before**

```go
// increment increments i by one.
i++

// 旧实现，先留着
// if err != nil {
//     return nil, err
// }

// TODO: fix this
func (s *Server) Shutdown(ctx context.Context) error { ... }
```

**After**

```go
i++

// Shutdown stops accepting new requests and waits for in-flight handlers.
// It returns ctx.Err() if the deadline expires first.
func (s *Server) Shutdown(ctx context.Context) error { ... }
```

**不该改**

- 导出符号的 doc comment：Go 规范要求，必须保留并补全，不能因为「注释太多」删掉。
- 解释「为什么」的注释：非显然的取舍、数学推导、平台差异、规避某个 bug 的原因。
- 生成代码头部的 `// Code generated ... DO NOT EDIT.`。
- 带 issue 链接的 TODO：先确认 issue 仍开放。

**验证**：`gofmt`；`go doc <pkg>` 可读；删除注释后代码语义不变（本来就不该靠注释运行）。

---

## S9 过早抽象

**判据**：接口只有一个实现且定义在实现旁边；只有一个调用点的工厂；为「以后可能换实现」引入的中间层；接口方法集大于 3 且没有第二个实现。

**Before**

```go
type UserRepository interface {
	Get(ctx context.Context, id string) (*User, error)
	Save(ctx context.Context, u *User) error
}

type userRepository struct{ db *sql.DB }

func NewUserRepository(db *sql.DB) UserRepository { return &userRepository{db: db} }
```

**After**

```go
type UserStore struct{ db *sql.DB }

func NewUserStore(db *sql.DB) *UserStore { return &UserStore{db: db} }

// 当调用方真的需要替换实现（第二个实现或测试替身）时，在调用方包定义小接口：
// type userGetter interface { Get(ctx context.Context, id string) (*User, error) }
```

**不该改**

- 仓内契约层（port/adapter）明确要求的接口：那是架构边界，不是过早抽象。
- 测试替身已经存在、接口确实被两个实现使用。
- 标准库要求实现的接口（`http.Handler`、`io.Reader`）。
- 跨包公开 API 已经发布的接口：删除是 breaking。

**验证**：`go build ./...`；确认没有调用方依赖被删的接口；测试替身仍能注入。

---

## S10 包级可变状态 / init

**判据**：包级 `var` 是 map/slice/struct 且会被写；`func init()` 做 IO、启动 goroutine、读环境变量；测试之间靠全局变量传递状态。

**Before**

```go
var cache = map[string]string{}

func init() {
	loadFromEnv()
}

func Put(k, v string) { cache[k] = v }
```

**After**

```go
type Cache struct {
	mu    sync.Mutex
	items map[string]string
}

func NewCache() *Cache { return &Cache{items: map[string]string{}} }

func (c *Cache) Put(k, v string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items[k] = v
}
```

**不该改**

- 包级 `regexp.MustCompile`：不可变，且编译一次是正确做法。
- `//go:embed` 变量、注册表（如 `database/sql` 驱动、prometheus collector）：注册是标准库契约。
- 进程生命周期内只读的配置快照：确认没有写路径后可保留。

**验证**：`go test ./... -race`；并行测试不互相污染；`init` 删除后启动顺序仍正确。

---

## S11 接收者不一致

**判据**：同一类型有的方法用值接收者、有的用指针；接收者名 `this`/`self`/`me`；接收者在方法间叫法不同。

**Before**

```go
func (c Client) URL() string      { return c.url }
func (c *Client) SetURL(u string) { c.url = u }
func (this *Client) Do() error    { return nil }
```

**After**

```go
func (c *Client) URL() string      { return c.url }
func (c *Client) SetURL(u string)  { c.url = u }
func (c *Client) Do() error        { return nil }
```

**不该改**

- 小不可变值类型（如 `time.Time` 风格）可以全用值接收者，只要一致。
- 含 `sync.Mutex` 的类型必须用指针接收者，不能为了「一致性」改成值。
- 接口方法集要求值接收者时，按接口来。

**验证**：`go vet`；`go build ./...`；确认没有复制含锁结构体（`go vet` 的 copylocks）。

---

## S12 切片/map 别名与 nil 语义

**判据**：构造函数保存调用方传入的切片/map；getter 直接返回内部切片；同一 API 有时返回 `nil` 有时返回空切片；文档没说清所有权。

**Before**

```go
type Config struct{ paths []string }

func New(paths []string) *Config { return &Config{paths: paths} } // 调用方后续修改会穿透

func (c *Config) Paths() []string { return c.paths }              // 调用方可以改内部状态

func Names(in []string) []string {
	if len(in) == 0 {
		return []string{}   // 与 nil 语义不一致
	}
	return in
}
```

**After**

```go
func New(paths []string) *Config {
	return &Config{paths: append([]string(nil), paths...)}
}

func (c *Config) Paths() []string {
	return append([]string(nil), c.paths...)
}
```

**不该改**

- 明确文档化为「借用、调用方不得修改」的内部热路径 helper：拷贝会成为分配热点。
- 只读的包级常量切片。
- 性能敏感的序列化路径：先基准，后决定是否拷贝。

**验证**：`go test ./... -race`；补一条「修改入参/返回值不影响内部状态」的测试；`benchstat` 确认没有明显分配退化。

---

## S13 goroutine / 资源泄漏

**判据**：`go func()` 没有退出路径；`defer` 在长循环里堆积；`resp.Body`/`rows`/`file` 未关闭；启动 goroutine 却不等待；context 不是第一个参数。

**Before**

```go
func (s *Server) Start() {
	go func() {
		for {
			s.handle()          // 没有 ctx，也没有退出信号
		}
	}()
}

func fetch(ctx context.Context, url string) ([]byte, error) {
	resp, err := http.Get(url)   // 没带 ctx
	if err != nil {
		return nil, err
	}
	return io.ReadAll(resp.Body) // Body 没关
}
```

**After**

```go
func (s *Server) Start(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(s.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.handle(ctx)
			}
		}
	}()
}

func fetch(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}
```

**不该改**

- `main` 中随进程存活的全局 worker：有明确的进程退出即终止语义，且已文档化。
- `init` 中由标准库契约要求的注册（不是长期 goroutine）。
- 第三方库回调内部管理的 goroutine：不在本仓责任边界。

**验证**：`go test ./... -race`；`go vet`；若仓内已有 `goleak`，在测试里 `defer goleak.VerifyNone(t)`；压测/基准观察 goroutine 数。

---

## S14 测试坏味道

**判据**：`time.Sleep` 等异步；测试依赖执行顺序或共享全局；只断言 `err == nil` 不断言结果；一个测试覆盖十个场景；失败信息看不出输入。

**Before**

```go
func TestServer(t *testing.T) {
	s := NewServer()
	go s.Start()
	time.Sleep(100 * time.Millisecond)   // 不稳定
	if err := s.Health(); err != nil {
		t.Fatal(err)
	}
}
```

**After**

```go
func TestServerHealth(t *testing.T) {
	s := NewServer()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go s.Start(ctx)

	// 用轮询 + 超时替代固定 sleep，失败时打印最后一次错误
	deadline := time.Now().Add(2 * time.Second)
	for {
		err := s.Health()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("server not healthy within deadline: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
```

**不该改**

- 真实集成测试里必须等待外部系统就绪：可以保留 sleep，但要有上限、失败信息和跳过条件。
- 复现历史 bug 的回归测试：输入再怪也不要「整理」掉。
- 大型 golden 文件：看起来重复，但它是契约。

**验证**：`go test ./<pkg> -count=5`；`-race`；随机顺序（`-shuffle=on`）通过。

---

## S15 魔法字面量

**判据**：同一字面量在 ≥ 3 处出现且含义不证自明；数字带单位但没写单位；超时/重试/端口散落。

**Before**

```go
if attempt > 3 {
	time.Sleep(30 * time.Second)
}
srv := &http.Server{Addr: ":8085"}
```

**After**

```go
const (
	maxAttempts   = 3
	retryBackoff  = 30 * time.Second
	defaultAddr   = ":8085"
)
```

**不该改**

- `0`、`1`、`2` 这类结构性常量；循环边界。
- 测试数据里的具体值：它们就是输入，命名反而绕。
- 只出现一次、且紧邻注释说明的单位值。

**验证**：`go test ./...`；`grep` 确认替换完整；默认值不变。

---

## S16 布尔表达式难读

**判据**：`!(a > b)`、`ok == true`、三重否定、`if !(!x)`；条件里混合多个否定和 `&&`/`||`。

**Before**

```go
if !(scale > 0) {
	return errNoDispersion
}
if ok == true && !disabled {
	run()
}
```

**After**

```go
if scale <= 0 {          // 注意：仅当 scale 不是 NaN 时等价
	return errNoDispersion
}
if ok && !disabled {
	run()
}
```

**不该改**

- 浮点比较：`!(x > 0)` 对 `NaN` 为真，而 `x <= 0` 对 `NaN` 为假——语义不同，不能机械改写。
- 条件本身是领域规则（如「非正常且非停牌」），改写后反而偏离业务措辞。
- 生成的校验代码。

**验证**：针对边界值（0、负数、NaN、nil）补测试；`go test ./<pkg>`；确认分支覆盖没变。

---

## 使用顺序建议

1. 先清 P0：S4 死代码 → S8 注释里的死代码 → 格式。
2. 再清单文件 P1：S2 嵌套 → S1 过长 → S5 命名 → S16 布尔。
3. 然后碰跨文件：S3 重复 → S6 参数 → S7 错误处理。
4. 最后才考虑 S9/S10/S12/S13：这些要么是设计取舍，要么需要并发/性能证据，默认只报告。
