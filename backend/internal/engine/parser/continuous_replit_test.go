package parser
import("os";"strconv";"testing"
"context";"strings";"reflect")
func TestContinuousReplaceSplit(t *testing.T){

for _,r:=range []string{""," tag.p ","tag.p##x","tag.p##x##","tag.p##x##  y  ","tag.p##x##y####ignored","##","###","######","tag.p####y","tag.p## x ## y ##false##last"}{
 p:=strings.Split(r,"##"); want:=[3]string{strings.TrimSpace(p[0]),"",""};if len(p)>1{want[1]=p[1]};if len(p)>2{want[2]=p[2]}
 a,b,c,d:=splitReplace(r);if [3]string{a,b,c}!=want||d!=(len(p)>3){t.Fatalf("%q: %q/%q/%q/%v",r,a,b,c,d)}
}
ctx:=context.Background();e:=New(nil);node,err:=NewHTMLDocumentNode("<p>甲甲</p>");if err!=nil{t.Fatal(err)}
for _,c:=range []struct{r,w string}{{"p@text","甲甲"},{"p@text##甲##乙","乙乙"},{"p@text##甲##乙##","乙甲"}}{
 g,err:=e.EvalField(ctx,node,c.r);if err!=nil||!reflect.DeepEqual(g,c.w){t.Fatalf("%q: %q %v",c.r,g,err)}
}
rules:=[]string{"tag.p","p@text","a@href","tag.p##章##","tag.p##章##节##first","tag.p##章##节##first##ignored"}
run:=func(){for _,r:=range rules{b,_,_,_:=splitReplace(r);if b==""{t.Fatal("empty body")}}}
run();continuousReplaceSplitBudget(t,run)

}
func continuousReplaceSplitBudget(t *testing.T,run func()){
t.Helper();n:=testing.AllocsPerRun(40,run);t.Logf("CONT_ALLOC=%.2f",n)
if raw:=os.Getenv("YLR_CONT_MAX");raw!=""{v,err:=strconv.ParseFloat(raw,64);if err!=nil{t.Fatal(err)};if n>v{t.Errorf("CONT_ALLOCATION_BUDGET %.2f > %.2f",n,v)}}
}
