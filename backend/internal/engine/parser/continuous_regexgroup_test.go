package parser
import (
"os"
"strconv"
"testing"
"context"
"reflect"
"strings"
"errors"
)
func TestContinuousRegexGroup(t *testing.T){

for _, c:=range []struct{r,s string;want []string}{
  {"(甲)?乙","甲乙乙",[]string{"甲",""}},{"(a*)","b",[]string{"",""}},{"(甲)(乙)","甲乙",[]string{"甲"}},
  {"(甲)","乙",nil},{"","正文",[]string{"正文"}},{"乙","甲乙",[]string{"乙"}},
}{
 got,err:=evalRegex(c.r,c.s);if err!=nil||!reflect.DeepEqual(got,c.want){t.Fatalf("%q: %#v %v",c.r,got,err)}
}
if _,err:=evalRegex("(","");!errors.Is(err,ErrRuleSyntax){t.Fatalf("invalid pattern: %v",err)}
src:=strings.Repeat("第甲章 ",192);e:=New(nil);ctx:=context.Background()
run:=func(){got,err:=e.EvalList(ctx,":第(甲)章",src);if err!=nil||len(got)!=192||got[0]!="甲"||got[191]!="甲"{t.Fatalf("entry %d %v",len(got),err)}}
run();continuousRegexGroupBudget(t,run)

}
func continuousRegexGroupBudget(t *testing.T,run func()){
t.Helper()
n:=testing.AllocsPerRun(40,run);t.Logf("CONT_ALLOC=%.2f",n)
if raw:=os.Getenv("YLR_CONT_MAX");raw!=""{v,err:=strconv.ParseFloat(raw,64);if err!=nil{t.Fatal(err)};if n>v{t.Errorf("CONT_ALLOCATION_BUDGET %.2f > %.2f",n,v)}}
}
