package parser
import("os";"strconv";"testing"
"context";"strings";"reflect";"github.com/PuerkitoBio/goquery")
func TestContinuousCSSExclude(t *testing.T){

src:=`<ul><li>甲</li><li>乙</li><li>丙</li></ul>`;ctx:=context.Background();e:=New(nil)
for _,c:=range []struct{rule string;want []string}{
{"tag.li!0@text",[]string{"乙","丙"}},{"tag.li!-1@text",[]string{"甲","乙"}},{"tag.li!0.0@text",[]string{"乙"}},{"tag.li!0[0]@text",[]string{"乙"}},
{"tag.li!99@text",[]string{"甲","乙","丙"}},{"tag.li!-99@text",[]string{"甲","乙","丙"}},{"tag.li!0.999@text",[]string{}},
}{got,err:=e.EvalList(ctx,c.rule,src);if err!=nil||!reflect.DeepEqual(got,c.want){t.Fatalf("%q: %#v %v",c.rule,got,err)}}
d,err:=goquery.NewDocumentFromReader(strings.NewReader(src));if err!=nil{t.Fatal(err)}
if out:=selectElements(d.Selection,"tag.li!0");out.End().Length()!=3||d.Find("li").Length()!=3{t.Fatal("selection stack or source changed")}
big:="<ul><li>书源页眉</li>"+strings.Repeat("<li>章节</li>",192)+"<li>尾章</li></ul>"
run:=func(){got,err:=e.EvalListNodes(ctx,"tag.li!0",big);if err!=nil||len(got)!=193||got[0].Text()!="章节"||got[192].Text()!="尾章"{t.Fatalf("entry count=%d err=%v",len(got),err)}}
run();continuousCSSExcludeBudget(t,run)

}
func continuousCSSExcludeBudget(t *testing.T,run func()){
t.Helper();n:=testing.AllocsPerRun(40,run);t.Logf("CONT_ALLOC=%.2f",n)
if raw:=os.Getenv("YLR_CONT_MAX");raw!=""{v,err:=strconv.ParseFloat(raw,64);if err!=nil{t.Fatal(err)};if n>v{t.Errorf("CONT_ALLOCATION_BUDGET %.2f > %.2f",n,v)}}
}
