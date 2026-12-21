package parser
import("os";"strconv";"testing"
"reflect";"strings")
func TestContinuousPageNextRel(t *testing.T){

src:=`<div class="prenext">
  <a href="/part2" rel=" PREV   NeXt ">继续</a>
  <a href="/part3" rel="prev next">继续</a>
  <a href="/chapter" rel="next">下一章</a>
  <a href="/chapter2" rel="next">下章</a>
  <a href="/part4" rel=""> 下一页 </a>
  <a href="/part5" rel="other">下页</a>
  <a href="/ignore" rel="nextish">忽略</a>
</div>`
n,err:=NewHTMLDocumentNode(src);if err!=nil{t.Fatal(err)}
if got:=n.ContentPaginationLinks();!reflect.DeepEqual(got,[]string{"/part2","/part3","/part4","/part5"}){t.Fatalf("links %#v",got)}
root,err:=NewHTMLDocumentNode("<div class='prenext'>"+strings.Repeat("<a href='/part' rel='prev next alternate'>继续</a>",128)+"</div>");if err!=nil{t.Fatal(err)}
run:=func(){got:=root.ContentPaginationLinks();if len(got)!=128||got[0]!="/part"||got[127]!="/part"{t.Fatalf("links count %d",len(got))}}
run();continuousPageNextRelBudget(t,run)

}
func continuousPageNextRelBudget(t *testing.T,run func()){
t.Helper();n:=testing.AllocsPerRun(40,run);t.Logf("CONT_ALLOC=%.2f",n)
if raw:=os.Getenv("YLR_CONT_MAX");raw!=""{v,err:=strconv.ParseFloat(raw,64);if err!=nil{t.Fatal(err)};if n>v{t.Errorf("CONT_ALLOCATION_BUDGET %.2f > %.2f",n,v)}}
}
