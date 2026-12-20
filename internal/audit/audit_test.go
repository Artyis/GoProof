package audit

import (
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/tools/go/packages"
)

const example = `package demo

import ("fmt";"time";"encoding/json")

type Span struct{ Ticks int }
func Show(x Span)string{return fmt.Sprintf("%d units",x.Ticks/10)}

func Find(start time.Time, region, text string, mask int)(time.Time,error){
 z,err:=time.LoadLocation(region)
 if err!=nil{return time.Time{},err}
 t,err:=time.Parse("15:04",text)
 if err!=nil{return time.Time{},err}
 for j:=0;j<10;j++{
 day:=start.In(z).AddDate(0,0,j)
 at:=time.Date(day.Year(),day.Month(),day.Day(),t.Hour(),t.Minute(),0,0,z)
 if at.Format("15:04")==text && at.After(start) && mask & (1<<uint(at.Weekday()))!=0{return at,nil}
 }
 return time.Time{},fmt.Errorf("no date")
}
type Settings struct{Limit int}
type Row struct{Data string}
type Request struct{ First,Last string; Reserve int }
type Input struct{Suffix string}
func accepted(s Settings,req Request)bool{
 if len(req.First)+len(req.Last)+req.Reserve+12>s.Limit{return false}
 return true
}
func compose(s Settings,rows []Row,x Input)bool{
 initial:="init"
 if len(rows)>0{
 var items []string
 left:=min(128,max(0,s.Limit-len(initial)-len(x.Suffix)-24))
 for _,line:=range rows{
 if len(line.Data)<=left{items=append(items,line.Data);left-=len(line.Data)}
 }
 if len(items)>0{raw,_:=json.Marshal(items); initial+="items:"+string(raw)}
 }
 return accepted(s,Request{First:initial,Last:x.Suffix,Reserve:12})
}
`

func TestDiscoverAndMutate(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("go.mod", []byte("module demo\n\ngo 1.26.0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	analyze := func(src string) Report {
		t.Helper()
		if err := os.WriteFile("demo.go", []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
		pkgs, err := packages.Load(&packages.Config{Mode: packages.LoadSyntax}, ".")
		if err != nil {
			t.Fatal(err)
		}
		r, err := Analyze(pkgs, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err = r.Generate(t.TempDir(), true, time.Minute); err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := analyze(example)
	if len(r.Findings) != 4 {
		t.Fatalf("%+v", r)
	}
	for _, f := range r.Findings {
		if f.Rule == "error-lost" && f.Status == "CANDIDATE" {
			continue
		}
		if !strings.HasPrefix(f.Status, "CONFIRMED") || f.Witness == "" {
			t.Errorf("%+v", f)
		}
	}
	// Keep the integer quotient but restore the remainder. Widen the date
	// horizon. Check the actual encoded size before updating the payload.
	fixed := strings.NewReplacer(
		"%d units\",x.Ticks/10", "%d units + %d ticks\",x.Ticks/10,x.Ticks%10",
		"j<10", "j<16",
		"initial+=\"items:\"+string(raw)", "if len(raw)+6<=128-len(initial)-len(x.Suffix)-24{initial+=\"items:\"+string(raw)}",
	).Replace(example)
	corrected := analyze(fixed)
	if len(corrected.Findings) != 3 {
		t.Fatalf("expected two replays: %+v", corrected)
	}
	for _, f := range corrected.Findings {
		if f.Rule == "error-lost" && f.Status == "CANDIDATE" {
			continue
		}
		if f.Status != "NOT_REPRODUCED" {
			t.Errorf("false positive: %+v", f)
		}
	}
}

func TestNoWitnessWithoutMarker(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("go.mod", []byte("module demo\n\ngo 1.26.0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("code.go", []byte("package demo\n"), 0600); err != nil {
		t.Fatal(err)
	}
	pkg, err := packages.Load(&packages.Config{Mode: packages.LoadSyntax}, ".")
	if err != nil {
		t.Fatal(err)
	}
	r := Report{Findings: []Finding{{pkg: pkg[0], body: "t.Fatal(\"unrelated failure\")"}}}
	if err = r.Generate(t.TempDir(), true, time.Minute); err != nil {
		t.Fatal(err)
	}
	if r.Findings[0].Status != "UNKNOWN" {
		t.Fatal(r)
	}
}

func TestDiscardedHandles(t *testing.T) {
	t.Chdir(t.TempDir())
	files := map[string]string{"go.mod": "module demo\n\ngo 1.26.0\n", "demo.go": `package demo
 import("database/sql";"context")
 func Leak(c context.Context) context.Context{x,_:=context.WithCancel(c);return x}
 func OK(c context.Context){_,cancel:=context.WithCancel(c);defer cancel()}
 func Lost(db *sql.DB)error{_,err:=db.Begin();return err}
 func Closed(db *sql.DB)error{tx,err:=db.Begin();if err!=nil{return err};return tx.Rollback()}`}
	for name, data := range files {
		if err := os.WriteFile(name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	pkgs, err := packages.Load(&packages.Config{Mode: packages.LoadSyntax}, ".")
	if err != nil {
		t.Fatal(err)
	}
	report, err := Analyze(pkgs, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Findings) != 2 || report.Findings[0].Rule != "cancel-lost" || report.Findings[1].Rule != "sql-handle-lost" {
		t.Fatal(report)
	}
}

func TestLocalLifetimes(t *testing.T) {
	t.Chdir(t.TempDir())
	src := `package demo
import ("database/sql";"os";"fmt";"strings")
func Missing(db *sql.DB, skip bool)error{
 tx,err:=db.Begin();if err!=nil{return err}
 if skip{return nil}
 return tx.Commit()
}
func OK(db *sql.DB)error{
 tx,err:=db.Begin();if err!=nil{return err}
 defer tx.Rollback()
 return tx.Commit()
}
func Lost(db *sql.DB)error{
 tx,err:=db.Begin();if err!=nil{return err}
 tx.Commit()
 return nil
}
func File()string{
 file,err:=os.Open("a");if err!=nil{return ""}
 return file.Name()
}
func Pass()(*os.File,error){return os.Open("a")}
func Safe()string{f,err:=os.Open("a");if err!=nil{return ""};defer f.Close();return f.Name()}
func Format(){var b strings.Builder;fmt.Fprintf(&b,"hello");b.WriteString("!") }
func Write(f *os.File){fmt.Fprintln(f,"data")}
func Drop(){_,_=os.ReadFile("a")}
func Rows(db *sql.DB)error{
 r,err:=db.Query("SELECT 1");if err!=nil{return err}
 return r.Err()
}`
	for name, body := range map[string]string{"go.mod": "module demo\n\ngo 1.26.0\n", "demo.go": src} {
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	pkgs, err := packages.Load(&packages.Config{Mode: packages.LoadSyntax}, ".")
	if err != nil {
		t.Fatal(err)
	}
	r, err := Analyze(pkgs, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"demo.Missing": "tx-unfinished", "demo.Lost": "commit-error-lost", "demo.File": "file-unclosed", "demo.Write": "error-lost", "demo.Drop": "error-lost", "demo.Rows": "rows-unclosed"}
	for _, f := range r.Findings {
		if f.Status != "CANDIDATE" || want[f.Function] != f.Rule {
			t.Errorf("%+v", f)
		}
		delete(want, f.Function)
	}
	if len(want) != 0 {
		t.Fatal(want)
	}
}
