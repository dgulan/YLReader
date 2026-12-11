package cache
import("os";"strconv";"testing"
"context";"time";"errors")
func TestContinuousCacheFit(t *testing.T){

ctx:=context.Background(); now:=time.Unix(100,0); m:=NewMemoryWithLimit(12);m.now=func()time.Time{return now}
small:=[]byte("aa");big:=[]byte("bbbb");m.SetEX(ctx,"x",small,time.Second);m.SetEX(ctx,"y",[]byte("yyyy"),time.Second)
m.SetEX(ctx,"x",big,2*time.Second)
big[0]='z'
if m.UsedBytes()!=10||m.Len()!=2{t.Fatalf("accounting: %d %d",m.UsedBytes(),m.Len())}
val,err:=m.Get(ctx,"x");if err!=nil||string(val)!="bbbb"{t.Fatalf("copy %q %v",val,err)}
val[0]='z';val,err=m.Get(ctx,"x");if err!=nil||string(val)!="bbbb"{t.Fatalf("read copy %q %v",val,err)}
m.SetEX(ctx,"z",[]byte("zz"),time.Second)
if _,err=m.Get(ctx,"y");!errors.Is(err,ErrMiss){t.Fatalf("oldest %v",err)}
now=now.Add(time.Second+time.Nanosecond)
if _,err=m.Get(ctx,"x");err!=nil{t.Fatalf("replacement TTL %v",err)}
m.SetEX(ctx,"x",[]byte("012345678901234567"),time.Second)
if _,err=m.Get(ctx,"x");!errors.Is(err,ErrMiss){t.Fatalf("oversize %v",err)}
probe:=NewMemoryWithLimit(32);probe.SetEX(ctx,"x",[]byte("aa"),time.Minute)
v1:=[]byte("aa");v2:=[]byte("bbbb")
run:=func(){if err:=probe.SetEX(ctx,"x",v2,time.Minute);err!=nil{t.Fatal(err)};if err:=probe.SetEX(ctx,"x",v1,time.Minute);err!=nil{t.Fatal(err)}}
run();continuousCacheFitBudget(t,run)

}
func continuousCacheFitBudget(t *testing.T,run func()){
t.Helper();n:=testing.AllocsPerRun(40,run);t.Logf("CONT_ALLOC=%.2f",n)
if raw:=os.Getenv("YLR_CONT_MAX");raw!=""{v,err:=strconv.ParseFloat(raw,64);if err!=nil{t.Fatal(err)};if n>v{t.Errorf("CONT_ALLOCATION_BUDGET %.2f > %.2f",n,v)}}
}
