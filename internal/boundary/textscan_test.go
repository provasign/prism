package boundary

import (
	"fmt"
	"strings"
	"testing"
)

// scriptsOf runs the extractor on files whose functions are found by their
// declarations, and lists what it read, one line each.
func scriptsOf(t *testing.T, files map[string]string, modules ...string) string {
	t.Helper()
	var names []string
	var syms []Symbol
	for name, src := range files {
		names = append(names, name)
		lines := strings.Split(src, "\n")
		for i, l := range lines {
			indent := len(l) - len(strings.TrimLeft(l, " \t"))
			d := strings.TrimSpace(l)
			for _, p := range []string{"pub ", "async "} {
				d = strings.TrimPrefix(d, p)
			}
			kind, fn, parent := "function", "", ""
			switch {
			case strings.HasPrefix(d, "func ("):
				recv, rest, _ := strings.Cut(d[len("func ("):], ")")
				f := strings.Fields(recv)
				kind, parent, fn = "method", strings.TrimLeft(f[len(f)-1], "*"), strings.TrimSpace(rest)
			case strings.HasPrefix(d, "func "):
				fn = d[len("func "):]
			case strings.HasPrefix(d, "fn "):
				fn = d[len("fn "):]
			case strings.HasPrefix(d, "def "):
				fn = d[len("def "):]
				if indent > 0 {
					kind = "method"
					for j := i; j >= 0; j-- {
						if strings.HasPrefix(lines[j], "class ") {
							parent = strings.FieldsFunc(lines[j][6:], func(r rune) bool { return r == '(' || r == ':' })[0]
							break
						}
					}
				}
			default:
				continue
			}
			fn = fn[:strings.IndexAny(fn, "(<")]
			end := i + 1
			for j := i + 1; j < len(lines); j++ { // to the next line at this indent
				if x := lines[j]; strings.TrimSpace(x) != "" && len(x)-len(strings.TrimLeft(x, " \t")) <= indent && x[indent:] != ")" {
					if strings.HasPrefix(strings.TrimSpace(x), "}") {
						end = j + 1
					}
					break
				}
				end = j + 1
			}
			q := fn
			if parent != "" {
				q = parent + "." + fn
			}
			syms = append(syms, Symbol{Kind: kind, Name: fn, Qualified: q, Parent: parent, File: name, Line: i + 1, End: end, ID: name + "::" + q})
		}
	}
	res := Scripts(names, func() []string { return modules }, syms, func(f string) []string {
		if s, ok := files[f]; ok {
			return strings.Split(s, "\n")
		}
		return nil
	})
	var out []string
	for _, e := range res.Endpoints {
		s := e.Key[5:] + " " + e.From
		if e.Role == Calls {
			s = "-> " + s
			if e.Target != "" {
				s += " to " + e.Target
			}
		} else if e.Service != "" {
			s += " @" + e.Service
		}
		out = append(out, s)
	}
	for _, g := range res.Gaps {
		out = append(out, fmt.Sprintf("gap %s:%d", g.File, g.Line))
	}
	return strings.Join(out, "\n")
}

func same(t *testing.T, got, want string) {
	t.Helper()
	count := map[string]int{}
	for _, l := range strings.Split(strings.TrimSpace(want), "\n") {
		count[strings.TrimSpace(l)]++
	}
	for _, l := range strings.Split(got, "\n") {
		count[strings.TrimSpace(l)]--
	}
	for l, n := range count {
		if n != 0 {
			t.Errorf("%+d %q", n, l)
		}
	}
	if t.Failed() {
		t.Logf("read:\n%s", got)
	}
}

func TestGoRoutes(t *testing.T) {
	same(t, scriptsOf(t, map[string]string{
		"svc/orders/main.go": `package main

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"example.com/shop/svc/orders/users"
)

func main() {
	r := chi.NewRouter()
	r.Get("/health", func(w http.ResponseWriter, r *http.Request) {})
	r.Route("/api", func(r chi.Router) {
		r.Use(auth)
		r.Get("/orders/{id}", getOrder)
		r.With(paginate).Post("/orders", create)
		users.Register(r)
		r.Route("/admin", users.Admin)
	})
	r.Mount("/v2", v2())
	http.HandleFunc("GET /plain/{id}", getOrder)
	http.HandleFunc("/both", both)
}

func v2() http.Handler {
	r := chi.NewRouter()
	r.Delete("/orders/{id}", getOrder)
	return r
}

func getOrder(w http.ResponseWriter, r *http.Request) {}
func create(w http.ResponseWriter, r *http.Request) {}
func both(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
	}
}
`,
		"svc/orders/users/users.go": `package users

import "github.com/go-chi/chi/v5"

func Register(r chi.Router) {
	r.Get("/users/{id}", get)
}
func Admin(r chi.Router) {
	r.Delete("/users/{id}", get)
}
func get(w http.ResponseWriter, r *http.Request) {}
`}, "svc/orders/go.mod"), `
GET /health main @orders
GET /api/orders/{} getOrder @orders
GET /api/users/{} get @orders
DELETE /api/admin/users/{} get @orders
DELETE /v2/orders/{} getOrder @orders
GET /plain/{} getOrder @orders
GET /both both @orders
POST /both both @orders`)
}

// gorilla's chains, gin's groups and handlers held in fields, and a router
// of the project's own whose groups take a function without a parameter.
func TestGoRouterStyles(t *testing.T) {
	same(t, scriptsOf(t, map[string]string{
		"mux.go": `package a

import "github.com/gorilla/mux"

func gorilla(base string) {
	r := mux.NewRouter()
	r.HandleFunc(base+"/cart", viewCart).Methods(http.MethodGet, http.MethodHead)
	r.Methods("POST").Path("/pay").Handler(kit.NewServer(
		e.Pay,
		decode,
		encode,
	))
	s := r.PathPrefix("/sub").Subrouter()
	s.HandleFunc("/x", viewCart).Methods("PUT")
}
func viewCart(w http.ResponseWriter, r *http.Request) {}
func encode(ctx context.Context, w http.ResponseWriter, v any) error { return nil }
`,
		"gin.go": `package a

import "github.com/gin-gonic/gin"

type server struct {
	orders *OrderController
	admin  *AdminController
}

func (s *server) gin(g *gin.Engine, conf Conf) {
	api := g.Group(conf.Base + "/api/v1")
	api.GET("/orders/:id", auth, s.orders.Get)
	api.DELETE("/orders/:id", s.admin.Get)
	g.Group("/user").Use(auth).POST("", s.orders.Create)
	g.Group(name()).GET("/hidden", s.orders.Get)
}
func (c *OrderController) Get(ctx *gin.Context) {}
func (c *AdminController) Get(ctx *gin.Context) {}
func (c *OrderController) Create(ctx *gin.Context) {}
func (r *orderRepo) Create(o Order) {}
`,
		"own.go": `package a

func own() {
	m := web.NewRouter()
	more := func() {
		m.Get("/more", list)
	}
	m.Group("/repos", func() {
		m.Get("", list)
		m.Combo("/{id}", auth()).Get(list).Patch(bind(Form{}), edit)
		m.Group("/extra", more, auth())
		m.Group("/deep", func() {
			m.Delete("/{id}", edit)
		})
	}, auth())
	cache.Get("/not/a/route", key)
	cache.Get("/not/a/route/either", wrap(key))
	m.Get("/wrapped", signedIn, routing.Wrap(list))
	m.Group("/given", func(r routing.RouteRegister) {
		r.Get("/{id}", signedIn, routing.Wrap(hs.Elsewhere))
		r.Group("/deep", func(d routing.RouteRegister) {
			d.Put("/:id", signedIn, bind(Form{}), routing.Wrap(edit))
		})
		foldersOf(r, signedIn)
		cache.Get("/not/a/route/here", wrap(key))
	})
	g.Group(func(tx Tx) { tx.Get("/not/a/row", row) })
}
func notGiven(r *Cache) { r.Get("/not/a/route/again", wrap(key)) }
func foldersOf(routes routing.RouteRegister, auth web.Handler) {
	routes.Group("/folders", func(f routing.RouteRegister) {
		f.Get("/", auth, routing.Wrap(list))
	})
}
func list(ctx *context.APIContext) {}
func edit(ctx *context.APIContext) {}
`}), `
GET /cart viewCart
POST /pay gorilla
PUT /sub/x viewCart
GET /api/v1/orders/{} OrderController.Get
DELETE /api/v1/orders/{} AdminController.Get
POST /user OrderController.Create
GET /repos list
GET /repos/{} list
PATCH /repos/{} edit
GET /repos/extra/more list
DELETE /repos/deep/{} edit
GET /wrapped list
GET /given/{} 
PUT /given/deep/{} edit
GET /given/folders list`)
}

func TestPythonRoutes(t *testing.T) {
	same(t, scriptsOf(t, map[string]string{
		"app/main.py": `from fastapi import FastAPI
from app.api import items, router as api_router
from app.config import settings

app = FastAPI()
app.include_router(api_router, prefix=settings.API_PREFIX)
app.include_router(items.router, prefix="/plain")

@app.get("/health")
async def health():
    return {}
`,
		"app/config.py": `class Settings:
    API_PREFIX: str = "/api/v1"
`,
		"app/api/__init__.py": `from fastapi import APIRouter
from app.api import users

router = APIRouter()
router.include_router(users.router)
`,
		"app/api/users.py": `router = UserAPIRouter(prefix="/users")

@router.get("/{user_id}")
@cached(60)
def read_user(user_id: int):
    pass
`,
		"app/api/items.py": `router = APIRouter()

@router.post("")
def create_item():
    pass
`,
		"lib/legacy.py": `from fastapi import APIRouter
def mount_all(target):
    target.include_router(orders)
    target.include_router(orders, prefix="/old")
orders = APIRouter(prefix="/orders")
top = APIRouter(prefix="/lib")
mount_all(top)
hand_over(top)

@orders.get("/{id}")
def order(id):
    pass

stray = APIRouter(prefix="/stray")

@stray.get("/x")
def lost():
    pass
`,
		"flask_app/web.py": `bp = Blueprint("shop", __name__, url_prefix="/ignored")
app.register_blueprint(bp, url_prefix="/shop")

@bp.route("/cart/<int:id>", methods=["GET", "DELETE"])
def cart(id):
    pass

@cache.get("key")
def cached():
    pass
`,
		"site/urls.py": `urlpatterns = [path("api/", include("orders.urls"))]
`,
		"orders/urls.py": `urlpatterns = [
    path("orders/<int:pk>/", views.OrderView.as_view()),
    path("ping/", views.ping),
]
`,
		"orders/views.py": `class OrderView(View):
    def get(self, request, pk):
        pass
    def put(self, request, pk):
        pass

@require_http_methods(["POST"])
def ping(request):
    pass
`}), `
GET /health health
GET /api/v1/users/{} read_user
POST /plain create_item
GET /lib/orders/{} order
GET /lib/old/orders/{} order
gap lib/legacy.py:16
GET /shop/cart/{} cart
DELETE /shop/cart/{} cart
GET /api/orders/{} OrderView.get
PUT /api/orders/{} OrderView.put
POST /api/ping ping`)
}

func TestRustRoutes(t *testing.T) {
	same(t, scriptsOf(t, map[string]string{
		"src/main.rs": `fn run() {
    App::new()
        .route("/", web::get().to(home))
        .service(
            web::scope("/admin")
                .route("/users", web::post().to(handlers::create))
                .service(web::resource("/users/{id}").route(web::get().to(show)).route(web::delete().to(home))),
        )
        .service(web::scope("/api").configure(items::config))
        .route("/last", web::get().to(home));
}
fn axum() {
    Router::new()
        .route("/orders/:id", get(show).post(handlers::create))
        .nest("/v1", items::router());
}
async fn home() {}
async fn show() {}
`,
		"src/handlers.rs": `pub async fn create() {}
`,
		"src/items.rs": `pub fn config(cfg: &mut web::ServiceConfig) {
    cfg.service(list);
}
#[get("/items")]
async fn list() {}
pub fn router() -> Router {
    Router::new().route("/things", get(things))
}
async fn things() {}
`}), `
GET / home
POST /admin/users create
GET /admin/users/{} show
DELETE /admin/users/{} home
GET /api/items list
GET /last home
GET /orders/{} show
POST /orders/{} create
GET /v1/things things`)
	// Rocket: a handler is where its list is mounted, and one that is in no
	// list is not guessed at.
	same(t, scriptsOf(t, map[string]string{
		"src/main.rs": `fn launch() {
    rocket.mount([base, "/api"].concat(), core_routes())
}
`,
		"src/api/mod.rs": `pub use crate::api::core::routes as core_routes;
`,
		"src/api/core.rs": `pub fn routes() -> Vec<Route> {
    let mut r = routes![alive];
    r.append(&mut ciphers::routes());
    r
}
#[get("/alive")]
fn alive() {}
#[get("/lost")]
fn lost() {}
`,
		"src/api/ciphers.rs": `pub fn routes() -> Vec<Route> {
    routes![post_cipher]
}
#[post("/ciphers/<id>?<page>", data = "<x>")]
fn post_cipher() {}
`}), `
GET /api/alive alive
POST /api/ciphers/{} post_cipher
gap src/api/core.rs:8`)
}

// An API client is functions around the library, and functions around those.
func TestScriptCallsThroughHelpers(t *testing.T) {
	same(t, scriptsOf(t, map[string]string{
		"client.go": `package client

import "net/http"

func (c *Client) do(ctx context.Context, method, path string, body any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, nil)
	return err
}
func (c *Client) get(ctx context.Context, path string) error {
	return c.do(ctx, http.MethodGet, path, nil)
}
func (c *Client) Orders(ctx context.Context) error {
	return c.get(ctx, "/api/orders")
}
func (c *Client) Order(ctx context.Context, id string) error {
	return c.get(ctx, fmt.Sprintf("/api/orders/%s", id))
}
func (c *Client) Create(ctx context.Context, verb string) error {
	return c.do(ctx, "POST", "/api/orders", nil)
}
func Direct(id string) {
	host := getEnv("STOCK_URL", "http://stock:8080")
	http.Get(host + "/stock/" + id)
	http.Get("http://" + host2 + ":80/ping")
	http.Get(anything)
}
`,
		"client.py": `import httpx
API = "http://billing/v1"

def _request(self, method, path, **kw):
    return requests.request(method, f"{self.base}{path}", **kw)

def pay(invoice):
    return _request("POST", f"/invoices/{invoice}/pay")

async def direct(order_id):
    async with httpx.AsyncClient(base_url="http://orders") as client:
        await client.get(f"/orders/{order_id}")
    requests.post(API + "/refunds", json={})
    cache.get("/not/http")
`,
		"client.rs": `async fn proxy(client: &reqwest::Client, base: &str, path: &str) {
    let url = format!("{base}{path}");
    client.post(&url).json(&x).send().await;
}
async fn describe(client: &reqwest::Client) {
    proxy(client, &settings.url, "/generate/description").await;
    client.get(format!("{}/order/{}", url, id)).send();
    map.get("/not/http");
}
`}), `
-> GET /api/orders Client.Orders
-> GET /api/orders/{} Client.Order
-> POST /api/orders Client.Create
-> GET /stock/{} Direct to stock
-> GET /ping Direct
gap client.go:25
-> POST /invoices/{}/pay pay
-> GET /orders/{} direct to orders
-> POST /v1/refunds direct to billing
-> POST /generate/description describe
-> GET /order/{} describe`)
}
