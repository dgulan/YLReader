package textnorm
import (
"os"
"strconv"
"testing"
"regexp"
)
func TestContinuousChapterMarker(t *testing.T){

old:=regexp.MustCompile(`^[[:space:]]*(?:章|节|回|话|卷|篇|集)?`)
for _,suffix:=range []string{"", " ", "\u2003章甲","\v 章甲","\t节 正文","回回甲"," 话\n甲","卷 甲","篇章"," 集 甲","    没量词","ＡＢ","章"," 章  "}{
 in:=[]rune("12"+suffix)
 w:=labelKey(old.ReplaceAllString(suffix,""))
 if got:=cleanChapterTitle(in,2);got!=w{t.Fatalf("%q: %q != %q",suffix,got,w)}
}
samples:=[]string{"第123章 风起","第234回 归舟","第5节　雨过","第99章","第28篇 注解","第一百零八章 正文"}
want:=[]string{"n:123:风起","n:234:归舟","n:5:雨过","n:99","n:28:注解","n:108:正文"}
run:=func(){for i,v:=range samples{if g:=NormalizeChapter(v);g!=want[i]{t.Fatalf("%q: %q want %q",v,g,want[i])}}}
run();continuousChapterMarkerBudget(t,run)

}
func continuousChapterMarkerBudget(t *testing.T,run func()){
t.Helper()
n:=testing.AllocsPerRun(40,run);t.Logf("CONT_ALLOC=%.2f",n)
if raw:=os.Getenv("YLR_CONT_MAX");raw!=""{v,err:=strconv.ParseFloat(raw,64);if err!=nil{t.Fatal(err)};if n>v{t.Errorf("CONT_ALLOCATION_BUDGET %.2f > %.2f",n,v)}}
}
