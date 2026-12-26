package boundary

import (
	"strings"
	"testing"
)

func servletsOf(f *fixture) string {
	var web []string
	for name := range f.files {
		if isWebXML(name) || isStrutsXML(name) {
			web = append(web, name)
		}
	}
	read := func(file string) []string { return f.files[file] }
	res := Java(f.syms, nil, read)
	res.Merge(Servlets(func() []string { return web }, f.syms, read))
	res.PlaceServlets(func() []string { return web }, f.syms, read)
	res.DropTests()
	return show(res)
}

func want(t *testing.T, got, want string) {
	t.Helper()
	var lines []string
	for _, l := range strings.Split(want, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	if want = strings.Join(lines, "\n"); strings.TrimSpace(got) != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestServletsInWebXML(t *testing.T) {
	var f fixture
	f.add("src/com/acme/web/AccountServlet.java", `package com.acme.web;
public class AccountServlet extends HttpServlet {
    protected void doGet(HttpServletRequest req, HttpServletResponse res) {}
    protected void doPost(HttpServletRequest req, HttpServletResponse res) {}
    private void helper() {}
}`)
	f.add("src/com/acme/web/BaseServlet.java", `package com.acme.web;
public abstract class BaseServlet extends HttpServlet {
    protected void doPost(HttpServletRequest req, HttpServletResponse res) {}
}`)
	f.add("src/com/acme/web/UploadServlet.java", `package com.acme.web;
public class UploadServlet
        extends BaseServlet {
    void store() {}
}`)
	f.add("src/com/acme/other/AccountServlet.java", `package com.acme.other;
public class AccountServlet extends LibraryServlet {
    void x() {}
}`)
	f.files["WebContent/WEB-INF/web.xml"] = strings.Split(`<?xml version="1.0" encoding="ISO-8859-1"?>
<!DOCTYPE web-app PUBLIC "-//Sun Microsystems, Inc.//DTD Web Application 2.3//EN" "http://java.sun.com/dtd/web-app_2_3.dtd">
<web-app>
  <!-- <servlet-mapping><servlet-name>account</servlet-name><url-pattern>/old</url-pattern></servlet-mapping> -->
  <servlet>
    <servlet-name>account</servlet-name>
    <servlet-class>com.acme.web.AccountServlet</servlet-class>
  </servlet>
  <servlet><servlet-name>upload</servlet-name><servlet-class>com.acme.web.UploadServlet</servlet-class></servlet>
  <servlet><servlet-name>lib</servlet-name><servlet-class>com.acme.other.AccountServlet</servlet-class></servlet>
  <servlet><servlet-name>jsp</servlet-name><servlet-class>org.vendor.JspServlet</servlet-class></servlet>
  <servlet-mapping>
    <servlet-name>account</servlet-name>
    <url-pattern>/Account</url-pattern>
    <url-pattern>
      /account/*
    </url-pattern>
  </servlet-mapping>
  <servlet-mapping><servlet-name>upload</servlet-name><url-pattern>/upload</url-pattern></servlet-mapping>
  <servlet-mapping><servlet-name>upload</servlet-name><url-pattern>*.up</url-pattern></servlet-mapping>
  <servlet-mapping><servlet-name>lib</servlet-name><url-pattern>/lib</url-pattern></servlet-mapping>
  <servlet-mapping><servlet-name>jsp</servlet-name><url-pattern>/jsp</url-pattern></servlet-mapping>
</web-app>`, "\n")
	want(t, servletsOf(&f), `
	serves http:GET /account | /Account | target= | servlet | WebContent/WEB-INF/web.xml:14 AccountServlet.doGet
	serves http:POST /account | /Account | target= | servlet | WebContent/WEB-INF/web.xml:14 AccountServlet.doPost
	serves http:GET /account | /account | target= | servlet | WebContent/WEB-INF/web.xml:15 AccountServlet.doGet
	serves http:GET /account/{} | /account/* | target= | servlet | WebContent/WEB-INF/web.xml:15 AccountServlet.doGet
	serves http:POST /account | /account | target= | servlet | WebContent/WEB-INF/web.xml:15 AccountServlet.doPost
	serves http:POST /account/{} | /account/* | target= | servlet | WebContent/WEB-INF/web.xml:15 AccountServlet.doPost
	serves http:POST /upload | /upload | target= | servlet | WebContent/WEB-INF/web.xml:19 BaseServlet.doPost
	serves http:* /lib | /lib | target= | servlet | WebContent/WEB-INF/web.xml:21 AccountServlet
	gap WebContent/WEB-INF/web.xml:20 UploadServlet serves every path that ends in .up`)
}

func TestWebServletAnnotation(t *testing.T) {
	var f fixture
	f.add("src/main/java/com/acme/PingServlet.java", `package com.acme;
@WebServlet(name = "ping", urlPatterns = {"/ping", PingServlet.ALT})
public class PingServlet extends HttpServlet {
    static final String ALT = "/alive";
    protected void doGet(HttpServletRequest req, HttpServletResponse res) {}
}`)
	f.add("src/test/java/com/acme/StubServlet.java", `package com.acme;
@WebServlet("/stub")
public class StubServlet extends HttpServlet {
    protected void doGet(HttpServletRequest req, HttpServletResponse res) {}
}`)
	want(t, servletsOf(&f), `
	serves http:GET /alive | /alive | target= | servlet | src/main/java/com/acme/PingServlet.java:2 PingServlet.doGet
	serves http:GET /ping | /ping | target= | servlet | src/main/java/com/acme/PingServlet.java:2 PingServlet.doGet`)
}

func TestStrutsActions(t *testing.T) {
	var f fixture
	action := func(name string) {
		f.add("src/main/java/com/acme/"+name+".java", `package com.acme;
public class `+name+` extends Action {
    public ActionForward execute(ActionMapping m, ActionForm f) {}
    public String search() {}
}`)
	}
	action("ListAction")
	action("AdminAction")
	f.files["src/main/webapp/WEB-INF/web.xml"] = strings.Split(`<web-app>
<servlet><servlet-name>action</servlet-name><servlet-class>org.apache.struts.action.ActionServlet</servlet-class>
<init-param><param-name>config</param-name><param-value>/WEB-INF/struts-config.xml</param-value></init-param>
<init-param><param-name>config/admin</param-name><param-value>/WEB-INF/struts-config-admin.xml</param-value></init-param></servlet>
<servlet-mapping><servlet-name>action</servlet-name><url-pattern>*.do</url-pattern></servlet-mapping>
</web-app>`, "\n")
	f.files["src/main/webapp/WEB-INF/struts-config.xml"] = strings.Split(`<struts-config><action-mappings>
<action path="/accounts/list" type="com.acme.ListAction" name="listForm"><forward name="ok" path="/list.jsp"/></action>
<action path="/page" forward="/page.jsp"/>
</action-mappings></struts-config>`, "\n")
	f.files["src/main/webapp/WEB-INF/struts-config-admin.xml"] = strings.Split(`<struts-config><action-mappings>
<action path="/users" type="com.acme.AdminAction"/></action-mappings></struts-config>`, "\n")
	want(t, servletsOf(&f), `
	serves http:* /admin/users.do | /admin/users.do | target= | struts | src/main/webapp/WEB-INF/struts-config-admin.xml:2 AdminAction.execute
	serves http:* /accounts/list.do | /accounts/list.do | target= | struts | src/main/webapp/WEB-INF/struts-config.xml:2 ListAction.execute`)

	f = fixture{}
	action("ListAction")
	f.files["src/main/resources/struts.xml"] = strings.Split(`<struts>
<package name="accounts" namespace="/accounts" extends="struts-default">
<action name="search" class="com.acme.ListAction" method="search"><result>/a.jsp</result></action>
<action name="show" class="com.acme.ListAction"/>
<action name="*Edit" class="com.acme.ListAction"/>
</package></struts>`, "\n")
	want(t, servletsOf(&f), `
	serves http:* /accounts/search.action | /accounts/search.action | target= | struts | src/main/resources/struts.xml:3 ListAction.search
	serves http:* /accounts/show.action | /accounts/show.action | target= | struts | src/main/resources/struts.xml:4 ListAction.execute
	gap src/main/resources/struts.xml:5 a Struts action with a wildcard name`)
}

// A framework's servlet mapped below the root puts its routes there.
func TestFrameworkServletPath(t *testing.T) {
	var f fixture
	f.add("src/main/java/com/acme/A.java", `package com.acme;
@Controller
public class A {
    @GetMapping("/a")
    public String a() { return null; }
}`)
	f.files["src/main/webapp/WEB-INF/web.xml"] = strings.Split(`<web-app>
<servlet><servlet-name>api</servlet-name><servlet-class>org.springframework.web.servlet.DispatcherServlet</servlet-class></servlet>
<servlet-mapping><servlet-name>api</servlet-name><url-pattern>/api/*</url-pattern></servlet-mapping>
</web-app>`, "\n")
	want(t, servletsOf(&f), `serves http:GET /api/a | /api/a | target= | spring-mvc | src/main/java/com/acme/A.java:4 A.a`)

	f = fixture{}
	f.add("src/main/java/com/acme/App.java", `package com.acme;
@ApplicationPath("rest")
public class App extends Application {
}`)
	f.add("src/main/java/com/acme/B.java", `package com.acme;
@Path("/b")
public class B {
    @GET
    public String b() { return null; }
}`)
	f.files["src/main/resources/application.properties"] = []string{"server.servlet.context-path=/ctx"}
	want(t, servletsOf(&f), `serves http:GET /ctx/rest/b | /ctx/rest/b | target= | jax-rs | src/main/java/com/acme/B.java:4 B.b`)
}
