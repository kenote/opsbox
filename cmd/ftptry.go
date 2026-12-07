package main
import ("fmt"; "github.com/jlaffaye/ftp"; "time")
func main(){
 c,err:=ftp.Dial("localhost:2123", ftp.DialWithTimeout(5*time.Second)); fmt.Println("dial:",err); if err!=nil{return}
 fmt.Println("login:",c.Login("opsbox","opspass")); p,e:=c.Pwd(); fmt.Println("pwd:",p,e)
 es,e:=c.List("/"); fmt.Println("list:",len(es),e); c.Quit()
}
