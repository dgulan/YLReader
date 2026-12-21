package textnorm
import (
  "os"
  "strconv"
  "testing"

)
func TestContinuousAuthorLabel(t *testing.T) {

  decorated:=[]string{"作家名字","作 者","作者： 甲（著）","著:乙 著","\ufeff作\u200b者：丙（著）","   丁（ 著 ） ","戊著（著）","己(著）","庚著\v","作者作者","（著）","著","作者著作","Ｒｏｂｅｒｔ Ｌ．","Jose\u0301"}
  reference:=func(x string)string{a:=authorPrefixRe.ReplaceAllString(prepareLabel(x),"");return labelKey(authorSuffixRe.ReplaceAllString(a,""))}
  for _,x:=range decorated{if got,w:=NormalizeAuthor(x),reference(x);got!=w{t.Fatalf("%q: got %q want %q",x,got,w)}}
  names:=[]string{"普通作者名","平凡写作人","张三","Robert Martin","清风 明月","归舟"}
  expected:=[]string{"普通作者名","平凡写作人","张三","robertmartin","清风明月","归舟"}
  run:=func(){for i,n:=range names{if got:=NormalizeAuthor(n);got!=expected[i]{t.Fatalf("%q: %q",n,got)}}}
  run();continuousAuthorLabelBudget(t,run)

}
func continuousAuthorLabelBudget(t *testing.T, run func()) {
  t.Helper()
  n:=testing.AllocsPerRun(40,run)
  t.Logf("CONT_ALLOC=%.2f",n)
  if raw:=os.Getenv("YLR_CONT_MAX");raw!=""{
    max,err:=strconv.ParseFloat(raw,64);if err!=nil{t.Fatal(err)}
    if n>max {t.Errorf("CONT_ALLOCATION_BUDGET %.2f > %.2f",n,max)}
  }
}
