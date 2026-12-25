package boundary

import (
	"fmt"
	"strings"
	"testing"
)

func messagesOf(t *testing.T, files map[string]string, syms ...string) string {
	t.Helper()
	var names []string
	for n := range files {
		names = append(names, n)
	}
	var list []Symbol
	for _, s := range syms {
		var x Symbol
		fmt.Sscanf(s, "%s %s %d %d", &x.File, &x.Qualified, &x.Line, &x.End)
		x.Kind, x.Name = "method", lastSegment(x.Qualified)
		if i := strings.LastIndexByte(x.Qualified, '.'); i > 0 {
			x.Parent = x.Qualified[:i]
		}
		list = append(list, x)
	}
	res := Messages(names, list, func(f string) []string {
		if s, ok := files[f]; ok {
			return strings.Split(s, "\n")
		}
		return nil
	})
	var out []string
	for _, e := range res.Endpoints {
		w := "sends"
		if e.Role == Serves {
			w = "takes"
		}
		out = append(out, strings.TrimSpace(w+" "+e.Key+" "+e.From))
	}
	for _, g := range res.Gaps {
		out = append(out, fmt.Sprintf("gap %s:%d", g.File, g.Line))
	}
	return strings.Join(out, "\n")
}

func TestJavaMessages(t *testing.T) {
	same(t, messagesOf(t, map[string]string{
		"src/main/java/a/Orders.java": `class Orders {
  static final String QUEUE = "orders.new";
  @Value("${app.topics.paid}")
  private String paidTopic;
  @KafkaListener(topics = {"${app.topics.paid}", "refunds"}, groupId = "g")
  public void paid(Paid p) {
    rabbitTemplate.convertAndSend(QUEUE, p);
    rabbitTemplate.convertAndSend("shop.exchange", "orders.paid", p);
    kafkaTemplate.send(paidTopic, p);
    jmsTemplate.convertAndSend("LEGACY.Q", p);
    kafkaTemplate.send(topicFor(p), p); rabbitTemplate.convertAndSend("ping", "hello");
    userRepository.send("not-a-topic");
  }
  @RabbitListener(bindings = @QueueBinding(value = @Queue("mail"), exchange = @Exchange("shop.exchange")))
  public void mail(Mail m) {}
}`,
		"src/main/resources/application.yml": "app:\n  topics:\n    paid: orders-paid\n",
		"src/main/java/a/Config.java": `class Config {
  @Autowired TaskHandler handler;
  SimpleMessageListenerContainer container() {
    container.setQueueNames("tasks");
    container.setMessageListener(new MessageListenerAdapter(handler));
  }
}`,
		"src/main/java/a/TaskHandler.java": "class TaskHandler {\n  public void handleMessage(Task t) {}\n}",
	}, "src/main/java/a/Orders.java Orders.paid 5 13", "src/main/java/a/Orders.java Orders.mail 14 15", "src/main/java/a/Config.java Config.container 3 6",
		"src/main/java/a/TaskHandler.java TaskHandler.handleMessage 2 2"), `
takes topic:orders-paid Orders.paid
takes topic:refunds Orders.paid
sends topic:orders.new Orders.paid
sends topic:shop.exchange Orders.paid
sends topic:orders.paid Orders.paid
sends topic:orders-paid Orders.paid
sends topic:legacy.q Orders.paid
sends topic:ping Orders.paid
gap src/main/java/a/Orders.java:11
takes topic:mail Orders.mail
takes topic:shop.exchange Orders.mail
takes topic:tasks TaskHandler.handleMessage`)
}

// On a .NET bus the message's type is the address. An event that a mediator
// hands on inside the process is not sent anywhere.
func TestCSharpMessages(t *testing.T) {
	same(t, messagesOf(t, map[string]string{
		"Events.cs": `public record OrderPaidIntegrationEvent(int Id) : IntegrationEvent;
public record InvoiceMade(int Id) : IEvent;
public class OrderDomainEvent : INotification { }`,
		"PaidHandler.cs": `public class PaidHandler(ILogger log) : IIntegrationEventHandler<OrderPaidIntegrationEvent>
{
    public async Task Handle(OrderPaidIntegrationEvent e)
    {
        await _bus.PublishAsync(new InvoiceMade(e.Id));
        await _mediator.Publish(new OrderDomainEvent());
    }
}`,
		"Checkout.cs": `class Checkout {
    void Pay() {
        var evt = new OrderPaidIntegrationEvent(1);
        _log.Add(evt); smtp.Queue(new MailMessage("a"));
        var sender = serviceBusClient.CreateSender("invoices"); // ServiceBus
    }
}
class InvoiceConsumer : IConsumer<SubmitInvoice>
{
    public Task Consume(ConsumeContext<SubmitInvoice> c) => null;
}`}, "PaidHandler.cs PaidHandler.Handle 3 7", "Checkout.cs Checkout.Pay 2 6", "Checkout.cs InvoiceConsumer.Consume 10 10"), `
takes event:orderpaidintegrationevent PaidHandler.Handle
sends event:invoicemade PaidHandler.Handle
sends event:orderpaidintegrationevent Checkout.Pay
sends topic:invoices Checkout.Pay
takes event:submitinvoice InvoiceConsumer.Consume`)
}

func TestScriptMessages(t *testing.T) {
	same(t, messagesOf(t, map[string]string{
		"queue.js": `const amqp = require('amqplib');
async function start() {
  const q = process.env.ORDER_QUEUE;
  channel.sendToQueue(q, body);
  channel.consume('done', onDone);
  events.publish('local');
}`,
		"kafka.ts": `import { Kafka } from 'kafkajs';
const topic = 'orders';
async function run() {
  await producer.send({ topic, messages });
  await consumer.subscribe({ topics: ['a', 'b'], fromBeginning: true });
}`,
		"consumer.go": `package main
import "github.com/Azure/azure-sdk-for-go/sdk/messaging/azservicebus"
func start() {
	name := os.Getenv("ORDER_QUEUE")
	consume(ctx, name)
}
func consume(ctx context.Context, queue string) {
	r, err := client.NewReceiverForQueue(queue, nil)
}`,
		"worker.py": `from kafka import KafkaConsumer
def work():
    channel.basic_publish(exchange="", routing_key="jobs", body=b)
    for m in KafkaConsumer("orders", group_id="x"):
        pass
`}, "queue.js start 2 7", "kafka.ts run 3 6", "consumer.go start 3 6", "consumer.go consume 7 9", "worker.py work 2 5"), `
sends topic:${order_queue} start
takes topic:done start
sends topic:orders run
takes topic:a run
takes topic:b run
takes topic:${order_queue} consume
sends topic:jobs work
takes topic:orders work`)
}
