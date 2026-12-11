package parser
import (
  "os"
  "strconv"
  "testing"
  "context"
  "reflect"
  "strings"
)
func TestContinuousXPathLeaf(t *testing.T) {

  html:=`<p data-k=" 甲 "> 乙 </p><p>丙<b>丁</b><!--注-->戊</p><p class="empty"> </p><p id="fallback"> 己 </p>`
  checks:=[]struct{rule string;want []string}{
    {"//p[1]/text()",[]string{" 乙 "}},{"//p[1]/@data-k",[]string{" 甲 "}},
    {"//p[2]",[]string{"丙丁戊"}},{"//p[@class='empty'] || //p[@id='fallback']",[]string{" 己 "}},
  }
  for _,c:=range checks{got,err:=evalXPath(c.rule,html);if err!=nil||!reflect.DeepEqual(got,c.want){t.Fatalf("%s: %#v %v",c.rule,got,err)}}
  src:=strings.Repeat("<p> 正文 </p>",128);e:=New(nil);ctx:=context.Background()
  run:=func(){got,err:=e.EvalList(ctx,"@XPath://p/text()",src);if err!=nil||len(got)!=128||got[0]!=" 正文 "||got[127]!=" 正文 "{t.Fatalf("entry %#v %v",got,err)}}
  run();continuousXPathLeafBudget(t,run)

}
func continuousXPathLeafBudget(t *testing.T, run func()) {
  t.Helper()
  n:=testing.AllocsPerRun(40,run)
  t.Logf("CONT_ALLOC=%.2f",n)
  if raw:=os.Getenv("YLR_CONT_MAX");raw!=""{
    max,err:=strconv.ParseFloat(raw,64);if err!=nil{t.Fatal(err)}
    if n>max {t.Errorf("CONT_ALLOCATION_BUDGET %.2f > %.2f",n,max)}
  }
}
