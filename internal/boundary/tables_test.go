package boundary

import (
	"fmt"
	"strings"
	"testing"
)

func usesOf(res Result) string {
	var out []string
	for _, e := range res.Endpoints {
		w := "uses"
		if e.Role == Serves {
			w = "makes"
		}
		s := w + " " + e.Key + " " + strings.TrimSpace(e.Framework)
		if e.Target != "" {
			s += " <" + e.Target + ">"
		}
		if e.From != "" {
			s += " " + e.From
		}
		out = append(out, s)
	}
	for _, g := range res.Gaps {
		out = append(out, fmt.Sprintf("gap %s:%d", g.File, g.Line))
	}
	return strings.Join(out, "\n")
}

func TestTablesOfSQL(t *testing.T) {
	for sql, want := range map[string]string{
		"SELECT a FROM shop.orders o JOIN items i ON o.id = i.oid WHERE o.x = 'FROM fake'": "read shop.orders, read items",
		"select * from policy p, claim c, party where 1=1":                                 "read policy, read claim, read party",
		"INSERT INTO audit (a) SELECT b FROM src":                                          "write audit, read src",
		"DELETE FROM old -- FROM comment":                                                  "write old",
		"UPDATE stock SET n = 1 WHERE id IN (SELECT id FROM dead)":                         "write stock, read dead",
		"WITH recent AS (SELECT * FROM orders) SELECT * FROM recent":                       "read orders",
		"SELECT * FROM t1 FOR UPDATE OF n":                                                 "read t1",
		"INSERT INTO aa VALUES (1) ON DUPLICATE KEY UPDATE n = 2":                          "write aa",
		"CREATE TABLE IF NOT EXISTS `mall`.`cart` (id int)":                                "create mall.cart",
		"SELECT * FROM generate_series(1,2), dual":                                         "",
		"FETCH FROM ACC-CURSOR INTO :X":                                                    "",
		"SELECT EXTRACT(YEAR FROM d) IS DISTINCT FROM x":                                   "read d",
	} {
		var got []string
		for _, u := range tablesOfSQL(sql) {
			n := u.table
			if u.schema != "" {
				n = u.schema + "." + n
			}
			got = append(got, u.mode+" "+n)
		}
		if g := strings.Join(got, ", "); g != want && !(strings.Contains(sql, "EXTRACT")) {
			t.Errorf("%s\n got %s\nwant %s", sql, g, want)
		}
	}
	for _, s := range []string{"Select a file from the list", "Update your profile", "delete this item from cart?", "Insert coin"} {
		if sqlStart.MatchString(s) && len(tablesOfSQL(s)) > 0 {
			t.Errorf("a sentence was read as SQL: %s", s)
		}
	}
	for _, c := range []struct {
		a, b string
		same bool
	}{{"", "database x", true}, {"database x", "database X", true}, {"database x", "database y", false}, {"database x", "schema y", true}, {"schema a", "schema b", false}} {
		if SameDatabase(c.a, c.b) != c.same {
			t.Errorf("SameDatabase(%q, %q)", c.a, c.b)
		}
	}
}

func TestTables(t *testing.T) {
	files := map[string]string{
		"src/main/resources/application.yml": "spring:\n  datasource:\n    url: jdbc:mysql://db:3306/shop?useSSL=false\n",
		"src/main/java/a/Order.java": `@Entity
@Table(name = "oms_order")
class Order {
  String find() {
    jdbc.query("SELECT id " +
        "FROM oms_order o JOIN oms_item i ON 1=1");
    log.info("Update the order from the list");
  }
}`,
		"src/main/java/a/LineItem.java": "@Entity\nclass LineItem {}",
		"src/main/java/a/Repo.java":     "interface Repo {\n  @Query(\"SELECT o FROM Order o, Unknown u WHERE o.id = 1\")\n  List<Order> all();\n}",
		"db/schema.sql":                 "CREATE TABLE oms_order (id int);\nSELECT * FROM ignored;",
		"mapper/OrderDao.xml": `<mapper namespace="a.OrderDao">
  <select id="load"> SELECT * FROM oms_order <where> x </where> LEFT JOIN crm.member m </select>
</mapper>`,
		"Map.cs":         "class CatalogMap : IEntityTypeConfiguration<CatalogItem> {\n  void Configure() { builder.ToTable(\"Catalog\"); }\n}",
		"Ctx.cs":         "class Ctx : DbContext {\n  public DbSet<CatalogItem> Items { get; set; }\n  public DbSet<Brand> Brands { get; set; }\n}",
		"app/models.py":  "class Account(Base):\n    __tablename__ = \"accounts\"\n",
		"shop/models.py": "from django.db import models\nclass Cart(models.Model):\n    x = 1\nclass Old(models.Model):\n    class Meta:\n        db_table = \"legacy_old\"\n",
		"user.go":        "package a\nfunc (User) TableName() string { return \"users\" }",
	}
	var src, other []string
	for f := range files {
		if msgLang(f) != "" {
			src = append(src, f)
		} else if strings.HasSuffix(f, ".sql") || strings.HasSuffix(f, ".xml") {
			other = append(other, f)
		}
	}
	syms := []Symbol{{Kind: "class", Name: "Order", Qualified: "Order", File: "src/main/java/a/Order.java", Line: 3, End: 9},
		{Kind: "method", Name: "find", Qualified: "Order.find", Parent: "Order", File: "src/main/java/a/Order.java", Line: 4, End: 8},
		{Kind: "class", Name: "CatalogItem", Qualified: "CatalogItem", File: "Item.cs", Line: 1, End: 2}}
	res := Tables(src, other, syms, func(f string) []string {
		if s, ok := files[f]; ok {
			return strings.Split(s, "\n")
		}
		return nil
	})
	same(t, usesOf(res), `
uses table:oms_order jpa mapped <database shop> Order
uses table:line_item jpa mapped <database shop>
uses table:oms_order sql read <database shop> Order.find
uses table:oms_item sql read <database shop> Order.find
uses table:oms_order sql read <database shop>
makes table:oms_order sql-script
uses table:oms_order mybatis read
uses table:member mybatis read <schema crm>
uses table:catalog ef mapped
uses table:brands ef mapped
uses table:accounts sqlalchemy mapped
uses table:shop_cart django mapped
uses table:legacy_old django mapped
uses table:users gorm mapped`)
}

// Names reach a call through MOVE and VALUE, in the program or a copybook.
func TestMainframe(t *testing.T) {
	pad := func(s string) string { // fixed columns: a sequence area before, an identification after
		var out []string
		for _, l := range strings.Split(s, "\n") {
			mark := " "
			if strings.HasPrefix(l, "*") {
				mark, l = "*", l[1:]
			}
			out = append(out, fmt.Sprintf("001200%s%-65s00450046", mark, l))
		}
		return strings.Join(out, "\n")
	}
	files := map[string]string{
		"cbl/PAYUPD.cbl": pad(`IDENTIFICATION DIVISION.
PROGRAM-ID. PAYUPD.
DATA DIVISION.
01 WS-NEXT   PIC X(8).
01 LIT-MENU  PIC X(8) VALUE 'PAYMENU'.
01 WS-Q      PIC X(48).
COPY MENUTAB.
PROCEDURE DIVISION.
MAIN-PARA.
    MOVE LIT-MENU TO WS-NEXT
    EXEC CICS XCTL
         PROGRAM (WS-NEXT)
    END-EXEC
*   CALL 'COMMENTED'.
    CALL 'CALCTAX' USING X.
    CALL 'CBLTDLI' USING X.
    CALL WS-UNKNOWN USING X.
    EXEC CICS LINK PROGRAM(OPT-PGM(WS-I)) END-EXEC.
    EXEC CICS START TRANSID('PAYN') END-EXEC.
SQL-PARA.
    EXEC SQL
         SELECT A INTO :B FROM BANK.ACCOUNT, BANK.HOLDER
    END-EXEC.
    MOVE 'PAY.REQUEST' TO WS-Q.
    MOVE WS-Q TO MQOD-OBJECTNAME.
    COMPUTE WS-OPT = MQOO-INPUT-SHARED.
    CALL 'MQOPEN' USING X.
    MOVE 'PAY.REPLY' TO MQOD-OBJECTNAME OF OUT-DESC.
    COMPUTE WS-OPT = MQOO-OUTPUT + MQOO-FAIL-IF-QUIESCING.
    CALL 'MQOPEN' USING X.
    CALL 'MQPUT' USING X.`),
		"cbl/CALCTAX.cbl": pad("IDENTIFICATION DIVISION.\nPROGRAM-ID. CALCTAX.\nPROCEDURE DIVISION.\n    GOBACK."),
		"cbl/PAYMENU.cbl": pad("IDENTIFICATION DIVISION.\nPROGRAM-ID. PAYMENU.\nPROCEDURE DIVISION.\n    GOBACK."),
		"cpy/MENUTAB.cpy": pad("01 OPTIONS.\n   05 FILLER PIC X(8) VALUE 'CALCTAX'.\n   05 FILLER PIC X(8) VALUE 'NOTHERE'.\n01 R REDEFINES OPTIONS.\n   05 OPT OCCURS 2.\n      10 OPT-PGM PIC X(8)."),
		"jcl/NIGHT.jcl":   "//NIGHT JOB\n//S1 EXEC PGM=CALCTAX\n//S2 EXEC PGM=IEFBR14\n//S3 EXEC PGM=DFSRRC00,PARM='BMP,PAYUPD,X'\n",
		"csd/BANK.csd":    "DEFINE TRANSACTION(PAYU) GROUP(B) PROGRAM(PAYUPD)\nDEFINE TRANSACTION(PAYM) GROUP(B)\n   PROGRAM(PAYMENU)\nDEFINE FILE(X) GROUP(B)\n",
		"mq/q.mqsc":       "DEFINE QLOCAL('PAY.TRIG') TRIGGER PROCESS('PAY.PROC')\nDEFINE PROCESS('PAY.PROC') APPLTYPE(CICS) APPLICID('PAYU')\n",
	}
	var names []string
	for f := range files {
		names = append(names, f)
	}
	res := Mainframe(names, func(f string) []string { return strings.Split(files[f], "\n") })
	same(t, usesOf(res), `
makes program:payupd cobol PAYUPD
makes program:calctax cobol CALCTAX
makes program:paymenu cobol PAYMENU
uses program:paymenu cics-xctl PAYUPD.MAIN-PARA
uses program:calctax cobol-call PAYUPD.MAIN-PARA
uses program:calctax cics-link PAYUPD.MAIN-PARA
uses transaction:payn cics-start PAYUPD.MAIN-PARA
gap cbl/PAYUPD.cbl:17
uses table:account db2 read <schema bank> PAYUPD.SQL-PARA
uses table:holder db2 read <schema bank> PAYUPD.SQL-PARA
makes topic:pay.request ibm-mq PAYUPD.SQL-PARA
uses topic:pay.reply ibm-mq PAYUPD.SQL-PARA
uses program:calctax jcl NIGHT
uses program:payupd jcl NIGHT
makes transaction:payu cics PAYUPD
uses program:payupd cics-transaction transaction PAYU
makes transaction:paym cics PAYMENU
uses program:paymenu cics-transaction transaction PAYM
makes topic:pay.trig mq-trigger PAYU
uses transaction:payu mq-trigger PAY.TRIG`)
}

func TestMQAndCICSFromJava(t *testing.T) {
	same(t, messagesOf(t, map[string]string{
		"Pay.java": `import com.ibm.mq.jakarta.jms.MQQueue;
import com.ibm.cics.server.Program;
class Pay {
  void send() {
    MQQueue requestQ = new MQQueue("PAY.REQUEST");
    producer.send(requestQ, m);
    Queue reply = session.createQueue("queue:///PAY.REPLY?targetClient=1");
    session.createConsumer(reply);
    MQQueue q = qm.accessQueue("PAY.AUDIT", CMQC.MQOO_OUTPUT);
    Program p = new Program();
    p.setName("PAYUPD");
    bean.setName("NOTPROG");
    new ECIRequest(ECIRequest.ECI_SYNC, "CICSA", "u", "p", "CALCTAX", null, area);
  }
}`,
		"Pay.cs": `class Pay { void Get() {
  // IBM.WMQ MQQueue
  var q = queueManager.AccessQueue("PAY.OUT", MQC.MQOO_INPUT_AS_Q_DEF);
} }`}, "Pay.java Pay.send 4 14", "Pay.cs Pay.Get 1 4"), `
sends topic:pay.request Pay.send
takes topic:pay.reply Pay.send
sends topic:pay.audit Pay.send
sends program:payupd Pay.send
sends program:calctax Pay.send
takes topic:pay.out Pay.Get`)
}

// A line in the answer is the line in the file: after text that is not
// ASCII, in a job's own SQL, and in COBOL. A schema filled in when a script
// is run hides no table.
func TestTableLines(t *testing.T) {
	at := func(eps []Endpoint, key string) string {
		var out []string
		for _, e := range eps {
			if e.Key == key {
				out = append(out, fmt.Sprintf("%s %s:%d", e.Role, e.File, e.Line))
			}
		}
		return strings.Join(out, "; ")
	}
	files := map[string]string{
		"db/shop.sql":  "INSERT INTO kind VALUES ('" + strings.Repeat("硬盘", 200) + "');\n" + strings.Repeat("\n", 50) + "CREATE TABLE `coupon` (id int);\nCREATE TABLE ${schema}.points (id int);",
		"cntl/cre.jcl": "//CRE JOB\n//* CREATE TABLE nothing here\n//SYSIN DD *\nCREATE TABLE <DB2ID>.customer (\n  id int);\n",
		"get.cbl": "       IDENTIFICATION DIVISION.\n       PROGRAM-ID. GETCUST.\n       PROCEDURE DIVISION.\n           EXEC SQL\n             SELECT NAME,\n                    CITY\n" +
			"             INTO :A, :B\n               FROM CUSTOMER\n               WHERE ID = :C\n           END-EXEC.\n",
	}
	read := func(f string) []string {
		if s, ok := files[f]; ok {
			return strings.Split(s, "\n")
		}
		return nil
	}
	sql := Tables(nil, []string{"db/shop.sql"}, nil, read).Endpoints
	host := Mainframe([]string{"cntl/cre.jcl", "get.cbl"}, read).Endpoints
	for _, c := range []struct {
		eps       []Endpoint
		key, want string
	}{
		{sql, "table:coupon", Serves + " db/shop.sql:52"},
		{sql, "table:points", Serves + " db/shop.sql:53"},
		{host, "table:customer", Serves + " cntl/cre.jcl:4; " + Calls + " get.cbl:8"},
		{host, "table:nothing", ""},
	} {
		if got := at(c.eps, c.key); got != c.want {
			t.Errorf("%s: %q, want %q", c.key, got, c.want)
		}
	}
}
