package parser
import("os";"strconv";"testing"
"context";"strings";"errors";"reflect")
func TestContinuousRegexTOCGroup(t *testing.T){

ctx:=context.Background();e:=New(nil)
for _,c:=range []struct{rule,src string;want []string}{
{":(甲)?乙","甲乙乙",[]string{"甲",""}},{":(a*)","b",[]string{"",""}},{":(甲)(乙)","甲乙",[]string{"甲"}},{":(甲)","乙",[]string{}},{":乙","甲乙",[]string{"乙"}},
}{nodes,err:=e.EvalListNodes(ctx,c.rule,c.src);if err!=nil||nodes==nil{t.Fatalf("%q nodes:%v err:%v",c.rule,nodes,err)};got:=make([]string,len(nodes));for i,n:=range nodes{if n.Kind!=NodeText{t.Fatal("not text")};got[i]=n.Text()};if !reflect.DeepEqual(got,c.want){t.Fatalf("%q %#v",c.rule,got)}}
if _,err:=e.EvalListNodes(ctx,":(","");!errors.Is(err,ErrRuleSyntax){t.Fatalf("invalid expression: %v",err)}
src:=strings.Repeat("第甲章 ",192)+"第乙章"
run:=func(){nodes,err:=e.EvalListNodes(ctx,":第(甲|乙)章",src);if err!=nil||len(nodes)!=193||nodes[0].Text()!="甲"||nodes[192].Text()!="乙"{t.Fatalf("list len %d err %v",len(nodes),err)}}
run();continuousRegexTOCGroupBudget(t,run)

}
func continuousRegexTOCGroupBudget(t *testing.T,run func()){
t.Helper();n:=testing.AllocsPerRun(40,run);t.Logf("CONT_ALLOC=%.2f",n)
if raw:=os.Getenv("YLR_CONT_MAX");raw!=""{v,err:=strconv.ParseFloat(raw,64);if err!=nil{t.Fatal(err)};if n>v{t.Errorf("CONT_ALLOCATION_BUDGET %.2f > %.2f",n,v)}}
}
