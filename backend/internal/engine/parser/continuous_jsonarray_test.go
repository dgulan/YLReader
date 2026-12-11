package parser
import (
  "os"
  "strconv"
  "testing"
  "context"
  "reflect"
  "strings"
)
func TestContinuousJSONArray(t *testing.T) {

  const mixed = `{"values":[" 甲 ",null,3,true,{"k":1},["乙"],""],"empty":[],"single":"丙"}`
  want:=[]string{" 甲 ","","3","true",`{"k":1}`,`["乙"]`,""}
  if got:=jsonSegment(mixed,"values");!reflect.DeepEqual(got,want){t.Fatalf("mixed %#v",got)}
  if got:=jsonSegment(mixed,"empty");got==nil||len(got)!=0{t.Fatalf("empty %#v",got)}
  if got:=jsonSegment(mixed,"absent");got!=nil{t.Fatalf("missing %#v",got)}
  if got:=jsonSegment(mixed,"single");!reflect.DeepEqual(got,[]string{"丙"}){t.Fatalf("single %#v",got)}
  src:=`{"values":[`+strings.Repeat(`"章节",`,191)+`"尾章"]}`
  e:=New(nil);ctx:=context.Background()
  run:=func(){got,err:=e.EvalList(ctx,"$.values",src);if err!=nil||len(got)!=192||got[0]!="章节"||got[191]!="尾章"{t.Fatalf("entry count %d error %v",len(got),err)}}
  run();continuousJSONArrayBudget(t,run)

}
func continuousJSONArrayBudget(t *testing.T, run func()) {
  t.Helper()
  n:=testing.AllocsPerRun(40,run)
  t.Logf("CONT_ALLOC=%.2f",n)
  if raw:=os.Getenv("YLR_CONT_MAX");raw!=""{
    max,err:=strconv.ParseFloat(raw,64);if err!=nil{t.Fatal(err)}
    if n>max {t.Errorf("CONT_ALLOCATION_BUDGET %.2f > %.2f",n,max)}
  }
}
