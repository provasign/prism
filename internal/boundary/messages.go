package boundary

import (
	"path"
	"regexp"
	"strings"
)

// Services also talk through queues and topics. What takes a message is
// recorded as served and what sends one as a call, under one key, so that
// everything that follows a route follows a message too. The key is the
// name of the queue or topic ("topic:shipping-task"), or, on the .NET buses
// that route by it, the message's type ("event:OrderPaidIntegrationEvent").
//
// A name is often a setting. It is resolved from the module's own
// configuration when that says; a name that comes from the environment is
// kept as the variable's ("topic:${order_queue_name}"): two services that
// are given the same variable are most often given the same queue.

// TopicKey is the boundary key of a queue or topic.
func TopicKey(name string) string { return "topic:" + strings.ToLower(strings.TrimSpace(name)) }

// EventKey is the boundary key of a message type.
func EventKey(name string) string { return "event:" + strings.ToLower(name) }

// IsMessageKey reports whether a key names a queue, a topic or a message.
func IsMessageKey(key string) bool {
	return strings.HasPrefix(key, "topic:") || strings.HasPrefix(key, "event:")
}

// IsNamedKey reports whether a key is for something two sides share by its
// name alone: a queue, a message, a table, a program.
func IsNamedKey(key string) bool { return IsMessageKey(key) || IsTableKey(key) || IsProgramKey(key) }

// msgForm is one way a library names a queue or topic: the text up to the
// parenthesis or brace that opens what holds the name.
type msgForm struct {
	langs string // "java", "csharp", "js", "go", "python"
	via   string
	role  string
	re    *regexp.Regexp
	args  []int    // the arguments that may be the name; nil for a named one only
	named []string // properties or keyword arguments that hold it
	needs string   // a word the file must have
}

func form(langs, via, role, re string, args []int, needs string, named ...string) msgForm {
	return msgForm{langs, via, role, regexp.MustCompile(re), args, named, needs}
}

var msgForms = []msgForm{
	form("java", "kafka", Serves, `@KafkaListener\s*\(`, nil, "", "topics", "topicPattern"),
	form("java", "rabbitmq", Serves, `@RabbitListener\s*\(`, nil, "", "queues", "queuesToDeclare", "bindings"),
	form("java", "jms", Serves, `@JmsListener\s*\(`, nil, "", "destination"),
	form("java", "sqs", Serves, `@SqsListener\s*\(`, []int{0}, "", "value", "queueNames"),
	form("java", "service-bus", Serves, `@ServiceBusListener\s*\(`, []int{0}, "", "destination"),
	form("java", "messaging", Serves, `@Incoming\s*\(`, []int{0}, ""),
	form("java", "messaging", Calls, `@Outgoing\s*\(`, []int{0}, ""),
	form("java", "rabbitmq", Serves, `\bset(?:Queues|QueueNames)\s*\(`, []int{0, 1, 2}, "ListenerContainer"),
	form("java", "kafka", Calls, `\b\w*[kK]afka\w*\s*\.\s*send(?:Default)?\s*\(`, []int{0}, ""),
	form("java", "kafka", Calls, `\bnew\s+ProducerRecord\s*(?:<[^>]*>)?\s*\(`, []int{0}, ""),
	form("java", "rabbitmq", Calls, `\b\w*(?:[rR]abbit|[aA]mqp)\w*\s*\.\s*convertAndSend\s*\(`, []int{0, 1}, ""),
	form("java", "jms", Calls, `\b\w*[jJ]ms\w*\s*\.\s*(?:convertAndSend|send)\s*\(`, []int{0}, ""),
	form("java", "sqs", Calls, `\b\w*[sS]qs\w*\s*\.\s*send\w*\s*\(`, []int{0}, ""),
	form("java", "messaging", Calls, `\b\w*[sS]treamBridge\s*\.\s*send\s*\(`, []int{0}, ""),

	form("csharp", "service-bus", Serves, `\[ServiceBusTrigger\s*\(`, []int{0}, ""),
	form("csharp", "storage-queue", Serves, `\[QueueTrigger\s*\(`, []int{0}, ""),
	form("csharp", "event-hubs", Serves, `\[EventHubTrigger\s*\(`, []int{0}, ""),
	form("csharp", "service-bus", Serves, `\.\s*Create(?:Session)?(?:Processor|Receiver)\s*\(`, []int{0}, "ServiceBus"),
	form("csharp", "service-bus", Calls, `\.\s*CreateSender\s*\(`, []int{0}, "ServiceBus"),
	form("csharp", "kafka", Calls, `\.\s*Produce(?:Async)?\s*\(`, []int{0}, "Confluent.Kafka"),
	form("csharp", "kafka", Serves, `\.\s*Subscribe\s*\(`, []int{0}, "Confluent.Kafka"),
	form("csharp", "rabbitmq", Serves, `\.\s*BasicConsume(?:Async)?\s*\(`, []int{0}, "RabbitMQ", "queue"),
	form("csharp", "rabbitmq", Calls, `\.\s*BasicPublish(?:Async)?\s*\(`, []int{0, 1}, "RabbitMQ", "exchange", "routingKey"),

	form("js", "kafka", Calls, `\.\s*send\s*\(\s*\{`, nil, "kafka", "topic"),
	form("js", "kafka", Serves, `\.\s*subscribe\s*\(\s*\{`, nil, "kafka", "topic", "topics"),
	form("js", "rabbitmq", Calls, `\.\s*sendToQueue\s*\(`, []int{0}, ""),
	form("js", "rabbitmq", Calls, `\b\w*[cC]h(?:annel)?\w*\s*\.\s*publish\s*\(`, []int{0, 1}, "amqp"),
	form("js", "rabbitmq", Serves, `\b\w*[cC]h\w*\s*\.\s*consume\s*\(`, []int{0}, ""),
	form("js", "service-bus", Calls, `\.\s*createSender\s*\(`, []int{0}, "service-bus"),
	form("js", "service-bus", Serves, `\.\s*createReceiver\s*\(`, []int{0}, "service-bus"),
	form("js", "rabbitmq", Calls, `\bqueue\s*:\s*\{`, nil, "rabbitmq-amqp", "name"),
	form("js", "nestjs", Serves, `@(?:MessagePattern|EventPattern)\s*\(`, []int{0}, ""),
	form("js", "nestjs", Calls, `\bthis\s*\.\s*\w*[cC]lient\w*\s*\.\s*(?:emit|send)\s*(?:<[^(]*>)?\s*\(`, []int{0}, "@nestjs/microservices"),

	form("go", "kafka", Calls, `\bkafka\.(?:Writer|WriterConfig|Message)\s*\{`, nil, "", "Topic"),
	form("go", "kafka", Serves, `\bkafka\.ReaderConfig\s*\{`, nil, "", "Topic"),
	form("go", "kafka", Calls, `\bsarama\.ProducerMessage\s*\{`, nil, "", "Topic"),
	form("go", "kafka", Serves, `\.\s*ConsumePartition\s*\(`, []int{0}, "sarama"),
	form("go", "service-bus", Calls, `\.\s*NewSender\s*\(`, []int{0, 1}, "azservicebus"),
	form("go", "service-bus", Serves, `\.\s*NewReceiverFor(?:Queue|Subscription)\s*\(`, []int{0}, "azservicebus"),
	form("go", "amqp", Calls, `\.\s*NewSender\s*\(`, []int{1}, "go-amqp"),
	form("go", "amqp", Serves, `\.\s*NewReceiver\s*\(`, []int{1}, "go-amqp"),
	form("go", "rabbitmq", Calls, `\.\s*Publish(?:WithContext)?\s*\(`, []int{0, 1, 2}, "amqp091"),
	form("go", "rabbitmq", Serves, `\.\s*Consume(?:WithContext)?\s*\(`, []int{0, 1}, "amqp091"),
	form("go", "nats", Calls, `\b\w*(?:nc|nats|conn)\s*\.\s*Publish\s*\(`, []int{0}, "nats.go"),
	form("go", "nats", Serves, `\b\w*(?:nc|nats|conn)\s*\.\s*(?:Queue)?Subscribe\s*\(`, []int{0}, "nats.go"),

	form("python", "kafka", Serves, `\b(?:AIO)?KafkaConsumer\s*\(`, []int{0}, ""),
	form("python", "kafka", Serves, `\bconsumer\s*\.\s*subscribe\s*\(`, []int{0}, "afka", "topics"),
	form("python", "kafka", Calls, `\b\w*producer\w*\s*\.\s*(?:send|produce|send_and_wait)\s*\(`, []int{0}, "afka", "topic"),
	form("python", "rabbitmq", Calls, `\.\s*basic_publish\s*\(`, nil, "", "exchange", "routing_key"),
	form("python", "rabbitmq", Serves, `\.\s*basic_consume\s*\(`, []int{0}, "", "queue"),
	form("python", "service-bus", Calls, `\.\s*get_(?:queue|topic)_sender\s*\(`, []int{0}, "", "queue_name", "topic_name"),
	form("python", "service-bus", Serves, `\.\s*get_(?:queue|subscription)_receiver\s*\(`, []int{0}, "", "queue_name", "topic_name"),
}

// msgWords are what a file that names a queue or a message has in it.
var msgWords = []string{"afka", "abbit", "mqp", "jms", "Jms", "JMS", "sqs", "Sqs", "ServiceBus", "service-bus", "servicebus", "Listener", "@Incoming", "@Outgoing",
	"StreamBridge", "treamBridge", "QueueTrigger", "EventHub", "sarama", "nats", "MessagePattern", "EventPattern", "microservices", "basic_", "sendToQueue", "_sender", "_receiver"}

func namesQueues(text string) bool {
	for _, w := range msgWords {
		if strings.Contains(text, w) {
			return true
		}
	}
	return false
}

func msgLang(file string) string {
	switch {
	case ReadsNode(file):
		return "js"
	case ReadsDotNet(file):
		return "csharp"
	case strings.HasSuffix(file, ".java"):
		return "java"
	}
	if l := routeLang(file); l != "rust" {
		return l
	}
	return ""
}

// ReadsMessages reports whether the message extractor reads a file.
func ReadsMessages(file string) bool { return msgLang(file) != "" }

// newMsgScan reads the files of the languages the message and table
// extractors share.
func newMsgScan(files []string, syms []Symbol, read func(file string) []string) *msgScan {
	t := &textScan{files: map[string]*textFile{}, byFile: map[string][]*Symbol{}, byName: map[string][]*Symbol{}, seen: map[string]bool{},
		assigns: map[string]*regexp.Regexp{}, held: map[string]heldValue{}, paramsOf: map[*Symbol]map[string]int{}}
	for _, file := range files {
		lang := msgLang(file)
		if lang == "" || t.files[file] != nil || isTestFile(file) || testDir.MatchString("/"+file) {
			continue
		}
		lines := read(file)
		if lines == nil || t.res.tooLong(file, lines, 30000) {
			continue
		}
		t.files[file] = newTextFile(file, lang, lines)
		t.order = append(t.order, file)
	}
	byClass := map[string][]*Symbol{}
	for i := range syms {
		s := &syms[i]
		if t.files[s.File] == nil {
			continue
		}
		t.byFile[s.File] = append(t.byFile[s.File], s)
		if s.Kind == "function" || s.Kind == "method" {
			t.byName[s.Name] = append(t.byName[s.Name], s)
		} else if s.Kind != "constructor" {
			byClass[s.Name] = append(byClass[s.Name], s)
		}
	}
	return &msgScan{textScan: t, read: read, conf: map[string]map[string]configValue{}, byClass: byClass}
}

// Messages finds the queues, topics and message types a repository's code
// takes from and sends to.
func Messages(files []string, syms []Symbol, read func(file string) []string) Result {
	m := newMsgScan(files, syms, read)
	t := m.textScan
	for _, name := range t.order {
		f := t.files[name]
		m.host(f)
		if !namesQueues(f.text) {
			continue
		}
		for _, x := range msgForms {
			if x.langs == f.lang && (x.needs == "" || strings.Contains(f.text, x.needs)) {
				m.form(f, x)
			}
		}
	}
	m.events()
	t.res.sort()
	return t.res
}

type msgScan struct {
	*textScan
	read func(string) []string
	conf map[string]map[string]configValue // module -> its Spring configuration
	// byClass is the symbols that are no functions, by name.
	byClass map[string][]*Symbol
}

func (m *msgScan) form(f *textFile, x msgForm) {
	for _, loc := range f.code(x.re) {
		args, _ := f.args(loc[1], 16)
		var exprs []string
		for i, a := range args {
			name, v := property(a)
			if name == "" && len(x.args) == 0 && f.lang == "js" && jsHelperName.MatchString(v) {
				name = v // { topic }
			}
			hit := false
			for _, n := range x.named {
				hit = hit || name == n
			}
			if hit {
				exprs = append(exprs, v)
				continue
			}
			for _, n := range x.args {
				if i == n && name == "" {
					exprs = append(exprs, v)
				}
			}
		}
		if len(x.args) > 1 && len(args) < 3 && x.role == Calls && x.via == "rabbitmq" && f.lang == "java" {
			exprs = exprs[:min(1, len(exprs))] // (routing key, message): the message is no name
		}
		line := f.line(loc[0] + 1)
		found := false
		for _, e := range exprs {
			for _, name := range m.names(f, e, loc[0]+1) {
				found = true
				m.record(f, x.role, TopicKey(name), "topic "+name, x.via, line)
			}
		}
		if !found && len(exprs) > 0 {
			m.gap(f, line, "a queue or topic whose name is not written out")
		}
	}
}

var propertyName = regexp.MustCompile(`^@?(\w+)\s*[:=]\s*`)

// property splits an argument that is given by name: topics = "x",
// topic: 'x', queue='x'.
func property(arg string) (name, value string) {
	arg = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(arg), "{"))
	if loc := propertyName.FindStringSubmatchIndex(arg); loc != nil && !strings.HasPrefix(arg[loc[1]:], "=") && !strings.HasPrefix(arg[loc[3]:], "::") {
		return arg[loc[2]:loc[3]], arg[loc[1]:]
	}
	return "", arg
}

var (
	topicName   = regexp.MustCompile(`^[\w.\-/:]*[\w\-]$`)
	envName     = regexp.MustCompile(`^\$\{\w+\}$`)
	msgEnv      = regexp.MustCompile(`\b(?:process\.env\.(\w+)|System\.getenv\(\s*"(\w+)"\s*\)|Environment\.GetEnvironmentVariable\(\s*"(\w+)"\s*\))`)
	springValue = regexp.MustCompile(`^\$\{([\w.\-]+)(?::([^}]*))?\}$`)
	configCall  = regexp.MustCompile(`@Value\s*\(\s*"(\$\{[^"]+\})"\s*\)[^;]*?\b(\w+)\s*;`)
	msgList     = regexp.MustCompile(`^(?:new\s+(?:String|string)?\s*\[\]\s*|List\.of\s*|Arrays\.asList\s*|\[\]string\s*)?[\[{(](.*)[\]})]$`)
)

// names are the queues or topics an expression gives.
func (m *msgScan) names(f *textFile, expr string, at int) []string {
	expr = strings.TrimSpace(expr)
	if x := msgList.FindStringSubmatch(expr); x != nil && !strings.HasPrefix(expr, "(") {
		var out []string
		for _, part := range splitTop(x[1], ',') {
			out = append(out, m.names(f, part, at)...)
		}
		return out
	}
	// bindings = @QueueBinding(value = @Queue("q"), exchange = @Exchange("x"))
	if strings.HasPrefix(expr, "@") && !strings.Contains(expr, "(") {
		// value = @Queue: a queue the broker names. With no arguments to
		// read, the code below read the annotation itself again, for ever.
		return nil
	}
	if strings.HasPrefix(expr, "@QueueBinding") {
		var out []string
		args, _ := callArgs(expr, strings.IndexByte(expr, '(')+1, 6, f.str)
		for _, a := range args {
			if name, v := property(a); name == "value" || name == "exchange" {
				out = append(out, m.names(f, v, at)...)
			}
		}
		return out
	}
	if strings.HasPrefix(expr, "@Queue") || strings.HasPrefix(expr, "@Exchange") || strings.HasPrefix(expr, "new Queue(") {
		if args, _ := callArgs(expr, strings.IndexByte(expr, '(')+1, 1, f.str); len(args) > 0 {
			_, v := property(args[0])
			return m.names(f, v, at)
		}
	}
	var out []string
	for _, v := range m.valuesUp(f, expr, at, 0) {
		if x := springValue.FindStringSubmatch(v); x != nil && f.lang == "java" {
			v = m.setting(f.name, x[1], x[2])
		}
		v = strings.TrimPrefix(strings.TrimPrefix(v, "/queues/"), "/topics/")
		if v != "" && len(v) < 200 && (topicName.MatchString(v) || envName.MatchString(v)) {
			out = append(out, v)
		}
	}
	return out
}

// valuesUp is value, and for a parameter the values its callers give it.
func (m *msgScan) valuesUp(f *textFile, expr string, at, depth int) []string {
	if e := msgEnv.FindStringSubmatch(expr); e != nil {
		return []string{"${" + e[1] + e[2] + e[3] + "}"}
	}
	if txtIdent.MatchString(expr) { // a field that Spring fills in
		name := expr[strings.LastIndexByte(expr, '.')+1:]
		for _, x := range configCall.FindAllStringSubmatch(f.text, -1) {
			if x[2] == name {
				return []string{x[1]}
			}
		}
	}
	m.marking = true
	v, lit := m.value(f, expr, at, 0)
	m.marking = false
	mark := paramAtEnd.FindStringSubmatch(v)
	if mark == nil {
		if lit || envName.MatchString(v) || springValue.MatchString(v) {
			return []string{v}
		}
		return nil
	}
	fn := m.enclosing(f.name, f.line(at))
	if fn == nil || depth >= helperDepth {
		return nil
	}
	arg := 0
	for _, i := range m.params(fn) {
		if itoa(i) == mark[2] {
			arg = i
		}
	}
	near := 0
	for _, s := range m.byName[fn.Name] {
		if m.files[s.File].lang == f.lang && path.Dir(s.File) == path.Dir(fn.File) {
			near++
		}
	}
	if near != 1 {
		return nil
	}
	var out []string
	re := regexp.MustCompile(`(?:^|[^\w])` + regexp.QuoteMeta(fn.Name) + `\s*\(`)
	for _, name := range m.order {
		g := m.files[name]
		if g.lang != f.lang || path.Dir(name) != path.Dir(fn.File) || !strings.Contains(g.text, fn.Name) {
			continue
		}
		for _, loc := range g.find(re) {
			if in := m.enclosing(name, g.line(loc[0]+1)); in == fn {
				continue
			}
			if args, _ := g.args(loc[1], 20); len(args) > arg {
				for _, up := range m.valuesUp(g, args[arg], loc[0]+1, depth+1) {
					out = append(out, mark[1]+up)
				}
			}
		}
	}
	return out
}

// setting is a property of the module's Spring configuration, else its
// default, else "" .
func (m *msgScan) setting(file, key, def string) string {
	dir, ok := moduleOf(file)
	if !ok {
		return def
	}
	conf, seen := m.conf[dir]
	if !seen {
		conf = map[string]configValue{}
		prefix := "src/main/resources/"
		if dir != "" {
			prefix = dir + "/" + prefix
		}
		for _, name := range springConfigFiles {
			lines := m.read(prefix + name)
			if lines == nil {
				continue
			}
			var keys map[string]configValue
			if strings.HasSuffix(name, ".properties") {
				keys = propertiesKeys(lines)
			} else {
				keys = yamlKeys(lines)
			}
			for k, v := range keys {
				if _, dup := conf[k]; !dup {
					conf[k] = v
				}
			}
		}
		m.conf[dir] = conf
	}
	if v, ok := conf[key]; ok {
		return v.text
	}
	return def
}

func (m *msgScan) record(f *textFile, role, key, name, via string, line int) {
	e := Endpoint{Role: role, Method: "", Path: name, Key: key, Framework: via, File: f.name, Line: line}
	fn := m.enclosing(f.name, line)
	if role == Serves {
		if h := m.listener(f, line); h != nil {
			fn = h
			e.File, e.Line = h.File, h.Line
		} else {
			e.Inline = false
		}
	}
	if fn != nil {
		e.From, e.Symbol = fn.Qualified, fn.Key
	}
	if id := role + key + "\x00" + e.File + "\x00" + itoa(e.Line); !m.seen[id] {
		m.seen[id] = true
		m.res.Endpoints = append(m.res.Endpoints, e)
	}
}

var (
	listenerAdapter = regexp.MustCompile(`new\s+MessageListenerAdapter\s*\(\s*(\w+)\s*(?:,\s*"(\w+)")?`)
	annotationLine  = regexp.MustCompile(`^\s*[@\[]`)
)

// listener is the function a consumer names or is an annotation of.
func (m *msgScan) listener(f *textFile, line int) *Symbol {
	if line <= len(f.lines) && annotationLine.MatchString(f.lines[line-1]) {
		// The method the annotation is on: the first that ends after it.
		var best *Symbol
		for _, s := range m.byFile[f.name] {
			if (s.Kind == "method" || s.Kind == "function") && s.End >= line && s.Line >= line-8 && (best == nil || s.Line < best.Line) {
				best = s
			}
		}
		return best
	}
	// container.setMessageListener(new MessageListenerAdapter(handler, "handle"))
	if x := listenerAdapter.FindStringSubmatch(f.text); x != nil {
		method := x[2]
		if method == "" {
			method = "handleMessage"
		}
		if typ := regexp.MustCompile(`\b([A-Z]\w*)\s+` + regexp.QuoteMeta(x[1]) + `\s*[;,)=]`).FindStringSubmatch(f.text); typ != nil {
			for _, s := range m.byName[method] {
				if s.Parent == typ[1] || strings.HasSuffix(s.Parent, "."+typ[1]) {
					return s
				}
			}
		}
	}
	return nil
}

// --- .NET: messages routed by their type --------------------------------

var (
	busHandler   = regexp.MustCompile(`\b(?:class|record)\s+(\w+)[^{;]*?:\s*[^{;]*?\b(?:IIntegrationEventHandler|IConsumer|IHandleMessages|IMessageHandler|IEventHandler)\s*<\s*(\w+)\s*>`)
	busTypes     = regexp.MustCompile(`\b(?:class|record)\s+(\w+)(?:\s*<[^>]*>)?\s*(?:\([^{;]*?\))?\s*:\s*[^{;]*?\b(?:IntegrationEvent|IIntegrationEvent|IEvent|ICommand|IMessage)\b`)
	busSendNew   = regexp.MustCompile(`\.\s*(?:Publish|Send|Enqueue)(?:Async|Local)?\s*\(\s*new\s+(\w+)`)
	busSendType  = regexp.MustCompile(`\.\s*(?:Publish|Send)(?:Async)?\s*<\s*(\w+)\s*>\s*\(`)
	busNew       = regexp.MustCompile(`\bnew\s+(\w+)\s*[({]`)
	busInProcess = regexp.MustCompile(`\bIMediator\b|\bISender\b|\bMediatR\b`)
)

func (m *msgScan) events() {
	types := map[string]bool{} // message types this repository declares or handles
	var files []*textFile
	for _, name := range m.order {
		f := m.files[name]
		if f.lang != "csharp" || !strings.Contains(f.text, "Event") && !strings.Contains(f.text, "Message") && !strings.Contains(f.text, "ICommand") && !strings.Contains(f.text, "IConsumer") {
			continue
		}
		files = append(files, f)
		for _, x := range f.outside(f.find(busTypes)) {
			types[f.text[x[2]:x[3]]] = true
		}
	}
	for _, f := range files {
		for _, x := range f.outside(f.find(busHandler)) {
			class, event := f.text[x[2]:x[3]], f.text[x[4]:x[5]]
			if len(event) < 3 || strings.HasPrefix(event, "T") && len(event) > 1 && strings.ToUpper(event[1:2]) == event[1:2] {
				continue // a type parameter
			}
			// An interface called IEventHandler may be for events that never
			// leave the process.
			if !types[event] && !strings.HasSuffix(event, "IntegrationEvent") && !strings.Contains(f.text, "IConsumer<") && !strings.Contains(f.text, "IHandleMessages<") {
				continue
			}
			line := f.line(x[2])
			e := Endpoint{Role: Serves, Path: "message " + event, Key: EventKey(event), Framework: "message-bus", File: f.name, Line: line}
			for _, s := range m.byFile[f.name] {
				if s.Parent == class && (s.Name == "Handle" || s.Name == "Consume" || s.Name == "HandleAsync") {
					e.From, e.Symbol, e.Line = s.Qualified, s.Key, s.Line
				}
			}
			m.res.Endpoints = append(m.res.Endpoints, e)
		}
		sent := map[string]bool{}
		send := func(at int, typ string) {
			line := f.line(at)
			if id := typ + "\x00" + itoa(line); !sent[id] {
				sent[id] = true
				m.record(f, Calls, EventKey(typ), "message "+typ, "message-bus", line)
			}
		}
		for _, re := range []*regexp.Regexp{busSendNew, busSendType} {
			for _, x := range f.find(re) {
				typ := f.text[x[2]:x[3]]
				if types[typ] || strings.HasSuffix(typ, "IntegrationEvent") || !busInProcess.MatchString(f.text) && re == busSendNew && strings.Contains(f.text, "MassTransit") {
					send(x[0], typ)
				}
			}
		}
		// An event is made to be sent, wherever the bus is.
		for _, x := range f.outside(f.find(busNew)) {
			if typ := f.text[x[2]:x[3]]; types[typ] && (strings.HasSuffix(typ, "IntegrationEvent") || strings.HasSuffix(typ, "Message")) {
				send(x[0], typ)
			}
		}
	}
}

// --- IBM MQ's own classes, and CICS called from Java --------------------

var (
	mqClass     = regexp.MustCompile(`(?:\b(\w+)\s*=\s*)?(?:new\s+MQ(?:Queue|Topic)|\b[\w.()]*\.\s*(?:createQueue|createTopic|CreateQueue|CreateTopic|accessQueue|AccessQueue|accessTopic|AccessTopic))\s*\(`)
	mqLiteral   = regexp.MustCompile(`^"(?:queue|topic)://[^/]*/([^"?]+)[^"]*"$`)
	jcicsName   = regexp.MustCompile(`\b(\w+)\s*\.\s*setName\s*\(`)
	ctgRequest  = regexp.MustCompile(`\bnew\s+ECIRequest\s*\(`)
	hostProgram = regexp.MustCompile(`^[A-Z$#@][A-Z0-9$#@]{1,7}$`)
)

// host reads what Java and C# do with IBM MQ's classes, where a queue is
// opened by name and the use of it says which way, and the CICS programs
// Java calls.
func (m *msgScan) host(f *textFile) {
	if (f.lang == "java" || f.lang == "csharp") && (strings.Contains(f.text, "MQ") || strings.Contains(f.text, "jms") || strings.Contains(f.text, "NMS")) {
		for _, loc := range f.outside(f.find(mqClass)) {
			args, end := f.args(loc[1], 6)
			line := f.line(loc[1] - 1)
			var names []string
			for _, a := range args[:min(2, len(args))] {
				if x := mqLiteral.FindStringSubmatch(strings.TrimSpace(a)); x != nil {
					names = []string{x[1]}
				} else if names = m.names(f, a, loc[0]+1); len(names) > 0 {
					break
				}
			}
			if len(names) == 0 {
				if len(args) > 0 && args[0] != "" {
					m.gap(f, line, "a queue or topic whose name is not written out")
				}
				continue
			}
			sends, takes := false, false
			options := strings.ToUpper(strings.Join(args, " "))
			if strings.Contains(options, "OUTPUT") {
				sends = true
			}
			if strings.Contains(options, "INPUT") || strings.Contains(options, "BROWSE") {
				takes = true
			}
			if loc[2] >= 0 && !sends && !takes {
				v := regexp.QuoteMeta(f.text[loc[2]:loc[3]])
				rest := f.text[min(end, len(f.text)):]
				sends = regexp.MustCompile(`(?i)\b(?:send|createProducer|createSender|createPublisher)\s*\(\s*(?:this\.)?` + v + `\b|\b` + v + `\s*\.\s*put\s*\(`).MatchString(rest)
				takes = regexp.MustCompile(`(?i)\b(?:createConsumer|createReceiver|createSubscriber|createDurableSubscriber)\s*\(\s*(?:this\.)?` + v + `\b|\b` + v + `\s*\.\s*get\s*\(`).MatchString(rest)
			}
			for _, n := range names {
				if sends {
					m.record(f, Calls, TopicKey(n), "topic "+n, "ibm-mq", line)
				}
				if takes {
					m.record(f, Serves, TopicKey(n), "topic "+n, "ibm-mq", line)
				}
			}
			if !sends && !takes {
				m.gap(f, line, "a queue that is opened, and not seen used")
			}
		}
	}
	if f.lang != "java" {
		return
	}
	program := func(expr string, at int, via string) {
		for _, n := range m.valuesUp(f, expr, at, 0) {
			if n = strings.TrimSpace(n); hostProgram.MatchString(n) {
				m.record(f, Calls, ProgramKey(n), "program "+n, via, f.line(at))
			}
		}
	}
	if strings.Contains(f.text, "com.ibm.cics.server") {
		for _, loc := range f.outside(f.find(jcicsName)) {
			if !regexp.MustCompile(`\bProgram\s+` + regexp.QuoteMeta(f.text[loc[2]:loc[3]]) + `\b|\b` + regexp.QuoteMeta(f.text[loc[2]:loc[3]]) + `\s*=\s*new\s+Program\b`).MatchString(f.text) {
				continue
			}
			if args, _ := f.args(loc[1], 1); len(args) > 0 {
				program(args[0], loc[0]+1, "jcics")
			}
		}
	}
	for _, loc := range f.outside(f.find(ctgRequest)) {
		args, _ := f.args(loc[1], 12)
		if len(args) > 4 { // (type, server, user, password, program, …)
			program(args[4], loc[0]+1, "cics-gateway")
		}
	}
}
