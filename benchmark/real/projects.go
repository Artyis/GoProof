package main

// These are external specifications. Only proof comments are inserted.
// All integer predicates are mathematical, independent of host overflow.
type contract struct{ name, requires, ensures string }
type target struct {
	module, version, sum, dir, file, pkg string
	contracts                            []contract
	oracle                               string
}

const imath = "github.com/adam-lavrik/go-imath"

func integers(pkg, lo, hi string) target {
	return target{imath, "v0.0.0-20210910152346-265a42a96f0b", "h1:g9SuFmxM/WucQFKTMSP+irxyf5m0RiUJreBDhGI6jSA=", pkg, pkg + ".go", pkg, []contract{
		{"Min", "", "(result==value_0 || result==value_1) && result<=value_0 && result<=value_1"},
		{"Max", "", "(result==value_0 || result==value_1) && result>=value_0 && result>=value_1"},
		{"Mins", "len(values)==1", "(result==value || result==values[0]) && result<=value && result<=values[0]"},
		{"Maxs", "len(values)==1", "(result==value || result==values[0]) && result>=value && result>=values[0]"},
		{"MinSlice", "len(values)==2", "(result==values[0] || result==values[1]) && result<=values[0] && result<=values[1]"},
		{"MaxSlice", "len(values)==2", "(result==values[0] || result==values[1]) && result>=values[0] && result>=values[1]"},
	}, `
 for i:=` + lo + `;i<=` + hi + `;i++{for j:=` + lo + `;j<=` + hi + `;j++{
  a,b:=T(i),T(j)
  low,high:=a,b
  if b<a{low,high=b,a}
  check("Min",Min(a,b)==low,i,j)
  check("Max",Max(a,b)==high,i,j)
  check("Mins",Mins(a,b)==low,i,j)
  check("Maxs",Maxs(a,b)==high,i,j)
  check("MinSlice",MinSlice([]T{a,b})==low,i,j)
  check("MaxSlice",MaxSlice([]T{a,b})==high,i,j)
 }}
 `}
}

// Parent and fixing commit of dustin/go-humanize#40bf541. Both signs
// are checked so that the control also has an independent positive case.
func ordinal(version, sum string) target {
	return target{"github.com/dustin/go-humanize", version, sum, ".", "ordinals.go", "humanize", []contract{
		{"Ordinal", "x==-1 || x==1", `(x==-1 && result=="-1st") || (x==1 && result=="1st")`},
	}, `
 for _,n:=range []int{-1,1}{
  want:="1st";if n<0{want="-1st"}
  got:=Ordinal(n)
  check("Ordinal",got==want,n)
  if n<0 {a:=results["Ordinal"];a.MinusOne=got;results["Ordinal"]=a}
 }
 `}
}

var projects = []target{
	ordinal("v1.1.1-0.20261211012758-d52b465e55e7", "h1:iSJv3BDIExjHqtavVmyv8pDVNF4iU+22Qqbu/HpNJ2A="),
	ordinal("v1.1.1-0.20261211012931-40bf541cde25", "h1:MFoEJY0C5EHF2yzmEYb32o6X+gtSDsDurcLWNsurgE4="),
	{"github.com/shopspring/decimal", "v1.4.0", "h1:bxl37RwXBklmTi0C79JfXCEBD1cqqHt0bbgBAGFp81k=", ".", "decimal.go", "decimal", []contract{
		{"abs", "", "result>=0 && (result==n || result== -n)"},
	}, `
 probe:=func(x int32){
  want:=int64(x);if want<0{want= -want}
  got:=int64(abs(x));check("abs",got==want,int(x));if got!=want{record("abs",int(got),int(want),int(x))}
 }
 for n:=-65536;n<=65536;n++{probe(int32(n))}
 for n:=0;n<1024;n++{probe(-2147483648+int32(n));probe(2147483647-int32(n))}
 if in:=probes["abs"][2];len(in)==1 && in[0]>=-2147483648 && in[0]<=2147483647 {
  n:=in[0];want:=n;if n<0{want= -n}
  s:=results["abs"];s.AutomaticReplay=&diff{in,int(abs(int32(n))),want};results["abs"]=s
 }
 // Real public caller. Do not construct a huge decimal expansion.
 a:=results["abs"];a.DecimalNew1MinInt32IsInteger=New(1,-2147483648).IsInteger();results["abs"]=a
 if New(1,-2147483647).IsInteger(){t.Fatal("adjacent exponent control")}
 `},
	{"gonum.org/v1/gonum", "v0.16.0", "h1:5+ul4Swaf3ESvrOnidPp4GZbzf0mxVQpDCYUQE7OJfk=", "stat/combin", "combin.go", "combin", []contract{
		{"Binomial", "n>=3037000495 && n<=3037000510 && k==2", "2*result==n*(n-1)"},
		{"NumPermutations", "n>=2 && n<=128 && k==2", "result==n*(n-1)"},
		{"Card", "len(dims)==2 && dims[0]>=1 && dims[0]<=16 && dims[1]>=1 && dims[1]<=16", "result==dims[0]*dims[1]"},
		{"IdxFor", "len(dims)==2 && len(sub)==2 && dims[0]==4 && dims[1]==5 && sub[0]>=0 && sub[0]<4 && sub[1]>=0 && sub[1]<5", "result==sub[0]*5+sub[1]"},
	}, `
 // Replay the actual automatic witness independently of the contract grid.
 // Reject invalid or expensive requests before invoking either implementation.
 if in:=probes["Binomial"][2];len(in)==2 {
  n,k:=in[0],in[1]
  if k>=0 && n>=k && (k<=16 || n-k<=16) {
   want:=new(big.Int).Binomial(int64(n),int64(k))
   if want.IsInt64() {
    a:=results["Binomial"];a.AutomaticReplay=&diff{in,Binomial(n,k),int(want.Int64())};results["Binomial"]=a
   }
  }
 }
 for n:=3037000495;n<=3037000510;n++{
  // Divide the even factor first, so the reference product fits int64.
  a,b:=n,n-1;if a%2==0{a/=2}else{b/=2}
  got:=Binomial(n,2);check("Binomial",got==a*b,n,2);if got!=a*b{record("Binomial",got,a*b,n,2)}
 }
 for n:=2;n<=128;n++{check("NumPermutations",NumPermutations(n,2)==n*(n-1),n,2)}
 for i:=1;i<=16;i++{for j:=1;j<=16;j++{check("Card",Card([]int{i,j})==i*j,i,j)}}
 for i:=0;i<20;i++{check("IdxFor",IdxFor([]int{i/5,i%5},[]int{4,5})==i,i/5,i%5)}
 `},
	integers("i8", "-128", "127"), integers("u8", "0", "255"),
	{"github.com/chzyer/readline", "v1.5.1", "h1:upd/6fQk4src78LMRzh5vItIt361/o4uq553V8B5sGI=", ".", "utils.go", "readline", []contract{
		{"LineCount", "screenWidth==80 && w>=0 && w<=4095", "80*result>=w && 80*result<w+80"},
		{"IsPrintable", "key>=0 && key<=126", "result==(key>=32)"},
		{"IsWordBreak", "i>=0 && i<=127", "result==!((i>=65 && i<=90)||(i>=97 && i<=122)||(i>=48 && i<=57))"},
	}, `
 for w:=0;w<=4095;w++{check("LineCount",LineCount(80,w)==(w+79)/80,80,w)}
 for i:=0;i<128;i++{
 if i<127{check("IsPrintable",IsPrintable(rune(i))==(i>=32),i)}
 check("IsWordBreak",IsWordBreak(rune(i))==!strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789",rune(i)),i)
 }
 `},
	{"github.com/russross/blackfriday/v2", "v2.0.1", "h1:lPqVAte+HuHNfhJ/0LC98ESWRz8afy9tM/0RK8m9o+Q=", ".", "markdown.go", "blackfriday", []contract{
		{"isspace", "", "result==(c==32 || (c>=9 && c<=13))"},
		{"ishorizontalspace", "", "result==(c==32 || c==9)"},
		{"isverticalspace", "", "result==(c>=10 && c<=13)"},
		{"isletter", "", "result==((c>=65 && c<=90)||(c>=97 && c<=122))"},
		{"isalnum", "", "result==((c>=48 && c<=57)||(c>=65 && c<=90)||(c>=97 && c<=122))"},
	}, `
 for i:=0;i<=255;i++{
 c:=byte(i)
 in:=func(chars string)bool{return strings.IndexByte(chars,c)>=0}
 letters:="abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
 check("isspace",isspace(c)==in(" \t\r\n\v\f"),i)
 check("ishorizontalspace",ishorizontalspace(c)==in(" \t"),i)
 check("isverticalspace",isverticalspace(c)==in("\r\n\v\f"),i)
 check("isletter",isletter(c)==in(letters),i)
 check("isalnum",isalnum(c)==in(letters+"0123456789"),i)
 }
 `},
}
