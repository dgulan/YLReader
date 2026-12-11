package parser
import (
  "os"
  "strconv"
  "testing"
  "context"
  "reflect"
  "strings"
  "github.com/PuerkitoBio/goquery"
)
func TestContinuousTextNodes(t *testing.T) {

  input:=`<p> 甲 <b>内</b> 乙 <!--注--> 丙 </p><p> <i>内</i> </p><p> 丁&amp;戊 </p><p><i>内</i> 己 </p>`
  doc,err:=goquery.NewDocumentFromReader(strings.NewReader(input));if err!=nil{t.Fatal(err)}
  want:=[]string{"甲\n乙\n丙","丁&戊","己"}
  if got:=getResultLast(doc.Find("p"),"textNodes");!reflect.DeepEqual(got,want){t.Fatalf("direct text %#v",got)}
  src:=strings.Repeat("<p> 正文 </p>",128)
  root,err:=NewHTMLDocumentNode(src);if err!=nil{t.Fatal(err)}
  e:=New(nil);ctx:=context.Background();expected:=strings.TrimSuffix(strings.Repeat("正文\n",128),"\n")
  run:=func(){got,err:=e.EvalContent(ctx,root,"p@textNodes");if err!=nil||got!=expected{t.Fatalf("entry len %d error %v",len(got),err)}}
  run();continuousTextNodesBudget(t,run)

}
func continuousTextNodesBudget(t *testing.T, run func()) {
  t.Helper()
  n:=testing.AllocsPerRun(40,run)
  t.Logf("CONT_ALLOC=%.2f",n)
  if raw:=os.Getenv("YLR_CONT_MAX");raw!=""{
    max,err:=strconv.ParseFloat(raw,64);if err!=nil{t.Fatal(err)}
    if n>max {t.Errorf("CONT_ALLOCATION_BUDGET %.2f > %.2f",n,max)}
  }
}
