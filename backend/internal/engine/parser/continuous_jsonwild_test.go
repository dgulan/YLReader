package parser
import (
"os"
"strconv"
"testing"
"context"
"reflect"
)
func TestContinuousJSONWild(t *testing.T){

const src=`{"chapters":[{"title":" 甲 "},{"title":"乙"}],"scalar":"丙","empty":[]}`
for _,c:=range []struct{rule,want string}{
 {"$.chapters[*].title","chapters.#.title"},{"$.chapters[*]","chapters.#.@this"},
 {"$[1].title","1.title"},{"$.chapters[0].title","chapters.0.title"},{"$[*]","#.@this"},{"$.scalar","scalar"},
}{
 if got:=toGJSONPath(c.rule);got!=c.want{t.Fatalf("%q: %q != %q",c.rule,got,c.want)}
}
e:=New(nil);ctx:=context.Background()
run:=func(){
 for _,c:=range []struct{r string;want []string}{
  {"$.chapters[*].title",[]string{" 甲 ","乙"}},{"$.chapters[0].title",[]string{" 甲 "}},
  {"$.chapters[*]",[]string{`{"title":" 甲 "}`,`{"title":"乙"}`}},
  {"$.empty[*]",[]string{}},
 }{got,err:=e.EvalList(ctx,c.r,src);if err!=nil||!reflect.DeepEqual(got,c.want){t.Fatalf("%q: %#v %v",c.r,got,err)}}
}
run();continuousJSONWildBudget(t,run)

}
func continuousJSONWildBudget(t *testing.T,run func()){
t.Helper()
n:=testing.AllocsPerRun(40,run);t.Logf("CONT_ALLOC=%.2f",n)
if raw:=os.Getenv("YLR_CONT_MAX");raw!=""{v,err:=strconv.ParseFloat(raw,64);if err!=nil{t.Fatal(err)};if n>v{t.Errorf("CONT_ALLOCATION_BUDGET %.2f > %.2f",n,v)}}
}
