package main

// Each family has one contract and two implementations. @ is a literal
// parameter, $ selects the original or the deliberately incorrect fragment.
type family struct{ name, property, body, good, bad string }
type group struct {
	name     string
	families []family
}

const support = `
package bench
import ("strings"; "unicode/utf8"; "sync"; "math"; "strconv")
type pair struct{ left,right int }
type amount int
func add(x,y int)int{return x+y}
func sub(x,y int)int{return x-y}
func double(x int)int{return x+x}
func nested(x,y int)int{return double(add(x,y))}
func assign(p *int,x int){*p=x}
func choose(x int)int{if x<0{return -x};return x}
func id[T ~int](x T)T{return x}
func isPointer[T ~int](x any)bool{_,ok:=x.(*T);return ok}
func isSlice[T ~int](x any)bool{_,ok:=x.([]T);return ok}
func (p pair) Sum()int{return p.left+p.right}
type summer interface{Sum()int}
func aliasWrite(p *amount,q *int,x int)int{*p=7;return *q+x}
func twice(p *int){*p+=*p}
`

var groups = []group{
	{"arithmetic", []family{
		{"Add", "result==x+@", "return x $ @", "+", "-"},
		{"Subtract", "result==x-@", "return $", "x-@", "@-x"},
		{"Scale", "result==x*@", "return x*$", "@", "(@+1)"},
		{"Negate", "result== -x+@", "return $+@", "-x", "x"},
		{"Abs", "result>=0 && (result==x-@ || result== @-x)", "d:=x-@;if d $ 0{return -d};return d", "<", ">"},
		{"Max", "result>=x && result>=@ && (result==x || result==@)", "return $(x,@)", "max", "min"},
		{"Min", "result<=x && result<=@ && (result==x || result==@)", "if x $ @ {return x};return @", "<", ">"},
		{"Clamp", "result>= -@ && result<=@", "return min(@,max($,x))", "-@", "-@-1"},
		{"SignedRem", "result==0 || (result<0)==(x<0)", "return $x%(@+1)", "+", "-"},
		{"Quotient", "result*(@+1)<=x+12 && (result+1)*(@+1)>x+12", "return (x+12)/$", "(@+1)", "@"},
		{"ZeroDiv", "result==1", "if x $ @ {return 1};return (x-@)/(x-@)", "==", "!="},
		{"Recompose", "result==x", "q:=x/(@+1);r:=x%(@+1);return q*(@+1) $ r", "+", "-"},
		{"Compound", "result==x+@", "y:=x;y $ @;return y", "+=", "-="},
		{"Increment", "result==x+@", "y:=x+@-1;y$;return y", "++", "--"},
		{"Swap", "result== @-x", "a,b:=x,@;a,b=$;return a-b", "b,a", "a,b"},
		{"ShortAnd", "result==0 || result==1", "if x $ @ && (x-@)/(x-@)==1{return 1};return 0", "!=", "=="},
		{"ShortOr", "result==1", "if x $ @ || (x-@)/(x-@)==1{return 1};return 0", "==", "!="},
		{"Int8Upper", "result==x+@+$", "return x+@+$", "104", "116"},
		{"Int8Lower", "result==x-@-$", "return x-@-$", "104", "117"},
		{"Int8Product", "result==x*$", "return x*$", "(@-1)", "(@+11)"},
	}},
	{"pointers", []family{
		{"Store", "result==x+@", "p:=new(int);*p=x;*p $ @;return *p", "+=", "-="},
		{"Indirect", "result==x", "p:=&x;q:=&p;**q $ @;return x-@", "+=", "-="},
		{"NilGuard", "result==x", "var p *int;if x!=@{p=&x};if p $ nil{return x};return *p", "==", "!="},
		{"CopyPointer", "result==x+@", "a:=x;p:=&a;q:=p;*q+=@;return $", "*p", "x"},
		{"Fresh", "result==x", "a,b:=new(int),new(int);*a=x;*b=x+@;return $", "*a", "*b"},
		{"Field", "result==x", "s:=pair{x,@};p:=&s.$;return *p", "left", "right"},
		{"Project", "result==x+@", "s:=pair{x,@};p:=&s;q:=&p.left;*q+=p.right;return $", "s.left", "s.right"},
		{"StructCopy", "result==x", "a:=pair{x,@};b:=a;b.left+=@;return $.left", "a", "b"},
		{"Retarget", "result==x", "a,b:=x,x+@;p:=&a;q:=p;p=&b;_=q;return *$", "q", "p"},
		{"NilCompare", "(x==@ && result==0)||(x!=@ && result==1)", "var p *int;if x!=@{p=&x};if p $ nil{return 0};return 1", "==", "!="},
		{"PointerEq", "result==1", "a,b:=x,@;p,q:=&a,&b;if x==@{q=p};if (p $ q)==(x==@){return 1};return 0", "==", "!="},
		{"TypedNil", "result==x", "var p *int;var i any=p;if i $ nil{return x};return x+@", "!=", "=="},
		{"NestedField", "result==x+@", "s:=struct{P *int}{&x};*s.P $ @;return x", "+=", "-="},
		{"LocalZero", "result==0", "var p *int;if x==@{p=new(int)};if p==nil{return 0};return *p$", "", "+@"},
		{"NamedAlias", "result==x+7", "var a amount;b:=0;_=b;return aliasWrite(&a,$,x+@)-@", "(*int)(&a)", "&b"},
	}},
	{"arrays", []family{
		{"First", "result==x", "a:=[2]int{x,@};return a[$]", "0", "1"},
		{"Last", "result==x", "a:=[]int{@,x};return a[len(a)$]", "-1", ""},
		{"ArrayCopy", "result==x", "a:=[2]int{x,@};b:=a;b[0]=@;return $[0]", "a", "b"},
		{"Window", "result==x", "a:=[]int{0,@,x};s:=a[1:];return s[$]", "1", "0"},
		{"Reslice", "result==x", "a:=[]int{@,x};s:=a[:1];return s[:$][1]", "cap(s)", "len(s)"},
		{"FullSlice", "result==1", "a:=[]int{x,@,0};s:=a[1:2:$];return cap(s)", "2", "3"},
		{"Backing", "result==x+@", "a:=[2]int{x,0};s:=a[:];s[$]+=@;return a[0]", "0", "1"},
		{"NestedSlice", "result==x", "a:=[]int{@,0,x,1};s:=a[1:];s=s[1:];return s[$]", "0", "1"},
		{"Lower", "result==x", "a:=[]int{x,@};i:=x-@;if i $ 0{return x};return a[i]", "!=", "=="},
		{"RangeSum", "result==x+@", "a:=[2]int{x,@};n:=0;for _,v:=range a{n $ v};return n", "+=", "-="},
		{"RangeCopy", "result==x", "a:=[2]int{@,x};r:=0;for i,v:=range $ {a[1]=@;if i==1{r=v}};return r", "a", "a[:]"},
		{"NilSlice", "result==x", "var a []int;if x==@{a=[]int{}};if (a $ nil)==(x==@){return x};return x+1", "!=", "=="},
		{"ThreeIndex", "result==1", "a:=[3]int{x,@};return len(a[1:2:$])", "3", "1+x-x"},
		{"StoreOffset", "result==x", "s:=[]int{@,@,@};b:=s[1:];b[0]=x;return s[$]", "1", "0"},
		{"ZeroArray", "result==0", "a:=[4]int{x,@};return a[$]", "3", "1"},
	}},
	{"business", []family{
		{"Transfer", "result==100+x", "a,b:=100,x;a-=@;b $ @;return a+b", "+=", "-="},
		{"Withdrawal", "result>=0", "b:=x+12;if b $ @ {return b-@};return b", ">=", "<"},
		{"Limit", "result<=@", "if x $ @ {return @};return x", ">", "<"},
		{"Authorize", "result==0 || x>=@", "if x $ @ {return 1};return 0", ">=", "<="},
		{"Fee", "result==x+12-@", "gross:=x+12;return gross $ @", "-", "+"},
		{"Reserve", "result>=@", "b:=x+12;if b<2*@{return @};return b-@$", "", "-1"},
		{"Version", "result==x+1", "v:=x;if x!=@{v++}else{v+=$};return v", "1", "2"},
		{"Idempotent", "result==x+@", "seen:=false;r:=x;for i:=0;i<2;i++{if !seen{r+=@;seen=$}};return r", "true", "false"},
		{"Expiration", "(x<@ && result==1)||(x>=@ && result==0)", "if x $ @ {return 1};return 0", "<", "<="},
		{"Quota", "result>=0 && result<=@", "n:=x+12;return min(n,$)", "@", "@+1"},
		{"Refund", "result==old(x)", "x-=@;x $ @;return x", "+=", "-="},
		{"Ledger", "result==x+12", "a:=pair{x+12,0};if a.left>=@{a.left-=@;a.right $ @};return a.left+a.right", "+=", "-="},
		{"Rollback", "x!=@ || result==x", "b:=x;b+=@;if x $ @ {b-=@};return b", "==", "!="},
		{"Transition", "(x==@ && result==2)||(x!=@ && result==1)", "state:=1;if x==@{state=$};return state", "2", "3"},
		{"Dedup", "result==x", "m:=map[int]int{0:x};if _,seen:=m[0];$seen{m[0]=@};return m[0]", "!", ""},
	}},
	{"concurrency", []family{
		{"Relay", "result==x+@", "ch:=make(chan int);go func(){ch<-x $ @}();return <-ch", "+", "-"},
		{"Buffer", "result==x", "ch:=make(chan int,@);ch<-x$;return <-ch", "", "+@"},
		{"FIFO", "result==x", "ch:=make(chan int,2);ch<-x;ch<-@;v:=<-ch;w:=<-ch;return $", "v+w-w", "w+v-v"},
		{"Close", "result==0", "ch:=make(chan int,1);if x $ @{ch<-@};close(ch);return <-ch", "> 12+", "=="},
		{"SelectReady", "result==x", "ch:=make(chan int,@);ch<-x;select{case y:=<-ch:return y$;default:return @}", "", "+@"},
		{"SelectEmpty", "result==x", "ch:=make(chan int,@);select{case y:=<-ch:return y;default:return x$}", "", "+@"},
		{"Mutex", "result==x+@", "var m sync.Mutex;m.Lock();v:=x $ @;m.Unlock();return v", "+", "-"},
		{"Join", "result==x+@", "var w sync.WaitGroup;w.Add(1);y:=x;go func(){defer w.Done();y $ @}();w.Wait();return y", "+=", "-="},
		{"Signal", "result==x+@", "ch:=make(chan int);y:=x;go func(){y $ @;ch<-1}();<-ch;return y", "+=", "-="},
		{"ClosedOK", "result==x", "ch:=make(chan int,@);close(ch);_,ok:=<-ch;if $ok{return x};return x+@", "!", ""},
	}},
	{"calls", []family{
		{"Direct", "result==x+@", "return $(x,@)", "add", "sub"},
		{"Order", "result==x-@", "return sub($)", "x,@", "@,x"},
		{"Nested", "result==2*(x+@)", "return nested(x,$)", "@", "-@"},
		{"Branch", "result>=0", "return $choose(x-@)", "+", "-"},
		{"Procedure", "result==x+@", "a:=x;assign(&a,x $ @);return a", "+", "-"},
		{"DoubleStore", "result==2*(x+@)", "a:=x+@;twice(&a);return a$", "", "+1"},
		{"Dispatch", "result==x+@", "var p summer=pair{x,$};return p.Sum()", "@", "-@"},
		{"Generic", "result==x+@", "return id[int](x $ @)", "+", "-"},
		{"AssertPtr", "result==x", "var p *int;if isPointer[$](p){return x};return x+@", "int", "amount"},
		{"AssertSlice", "result==x", "if isSlice[$]([]int{x,@}){return x};return @", "int", "amount"},
	}},
	{"stdlib", []family{
		{"Clone", "result==@", "s:=strings.Clone(\"#\");return len(s)$", "", "+1"},
		{"Byte", "result==97", "s:=strings.Clone(\"ab#\");if s[$]==97{return 97};return 0", "0", "1"},
		{"RuneStart", "result==x", "if utf8.RuneStart(\"é#\"[$]){return x};return x+1", "0", "1"},
		{"Compare", "result==x", "if strings.Compare(\"#\",\"\") $ 0{return x};return @", ">", "<"},
		{"Suffix", "result==x", "if strings.HasSuffix(\"a#\",$){return x};return @", "\"#\"", "\"b\""},
		{"Find", "result==@", "return strings.IndexByte(\"#z\",$)", "122", "97"},
		{"Trim", "result==1", "return len(strings.Trim(\"#z\",$))", "\"a\"", "\"!\""},
		{"Itoa", "result==x", "s:=strconv.Itoa(x+@);if len(s) $ 0{return x};return @", ">", "=="},
		{"AbsFloat", "result>=0", "if math.Abs(-@.0) $ 0{return 0};return -1", ">", "<"},
		{"Prefix", "result==x", "if strings.HasPrefix(\"#b\",$){return x};return @", "\"#\"", "\"b\""},
	}},
	{"combined", []family{
		{"LoopMap", "result==x+@", "m:=map[int]int{0:x};for i:=0;i<@;i++{m[0]$};return m[0]", "++", "--"},
		{"DeferResult", "r==x+@", "defer func(){r $ @}();return x", "+=", "-="},
		{"LoopCapture", "r==x", "for i:=0;i<@+1;i++{defer func(){r=x+i$}()};return", "", "+1"},
		{"Recover", "r==x", "defer func(){if recover()!=nil{r=x$}}();panic(@)", "", "+1"},
		{"SliceCall", "result==2*(x+@)", "a:=[]int{x,@};s:=a[:];return double(s[0] $ s[1])", "+", "-"},
	}},
}
