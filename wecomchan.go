package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"mime/multipart"
	"net/http"
	"os"
	"reflect"
	"time"

	"github.com/go-redis/redis/v8"
	"github.com/joho/godotenv"
)

/*-------------------------------  环境变量配置 begin  -------------------------------*/

// var Sendkey = GetEnvDefault("SENDKEY", "set_a_sendkey")
// var WecomCid = GetEnvDefault("WECOM_CID", "企业微信公司ID")
// var WecomSecret = GetEnvDefault("WECOM_SECRET", "企业微信应用Secret")
// var WecomAid = GetEnvDefault("WECOM_AID", "企业微信应用ID")
// var WecomToUID = GetEnvDefault("WECOM_TOUID", "@all")
// var RedisStat = GetEnvDefault("REDIS_STAT", "OFF")
// var RedisAddr = GetEnvDefault("REDIS_ADDR", "localhost:6379")
// var RedisPassword = GetEnvDefault("REDIS_PASSWORD", "")

var Sendkey = os.Getenv("SENDKEY")
var WecomCid = os.Getenv("WECOM_CID")
var WecomSecret = os.Getenv("WECOM_SECRET")
var WecomAid = os.Getenv("WECOM_AID")
var WecomToUID = os.Getenv("WECOM_TOUID")
var RedisStat = os.Getenv("REDIS_STAT")
var RedisAddr = os.Getenv("REDIS_ADDR")
var RedisPassword = os.Getenv("REDIS_PASSWORD")
var ctx = context.Background()

/*-------------------------------  环境变量配置 end  -------------------------------*/

/*-------------------------------  企业微信服务端API begin  -------------------------------*/

var GetTokenAPI = "https://qyapi.weixin.qq.com/cgi-bin/gettoken?corpid=%s&corpsecret=%s"
var SendMessageAPI = "https://qyapi.weixin.qq.com/cgi-bin/message/send?access_token=%s"
var UploadMediaAPI = "https://qyapi.weixin.qq.com/cgi-bin/media/upload?access_token=%s&type=%s"

/*-------------------------------  企业微信服务端API end  -------------------------------*/

const RedisTokenKey = "access_token"

type Msg struct {
	Content string `json:"content"`
}
type Pic struct {
	MediaID string `json:"media_id"`
}

type Markdown struct {
	Content string `json:"content"`
}

type JSONData struct {
	ToUser                 string   `json:"touser"`
	AgentID                string   `json:"agentid"`
	MsgType                string   `json:"msgtype"`
	DuplicateCheckInterval int      `json:"duplicate_check_interval"`
	Text                   Msg      `json:"text"`
	Image                  Pic      `json:"image"`
	Markdown               Markdown `json:"markdown"`
}

func init() {
	err := godotenv.Load()
	if err != nil {
		log.Fatalf("Error loading .env file: %v", err)
	}
}

// ParseJSON 将json字符串解析为map
func ParseJSON(jsonStr string) map[string]interface{} {
	var wecomResponse map[string]interface{}
	if string(jsonStr) != "" {
		err := json.Unmarshal([]byte(string(jsonStr)), &wecomResponse)
		if err != nil {
			log.Println("生成json字符串错误")
		}
	}
	return wecomResponse
}

// GetRemoteToken 从企业微信服务端API获取access_token，存在redis服务则缓存
func GetRemoteToken(corpID, appSecret string) string {
	getTokenURL := fmt.Sprintf(GetTokenAPI, corpID, appSecret)
	log.Println("getTokenURL==>", getTokenURL)
	resp, err := http.Get(getTokenURL)
	if err != nil {
		log.Println(err)
		return ""
	}
	defer resp.Body.Close()
	respData, err := io.ReadAll(resp.Body)
	if err != nil {
		log.Println(err)
	}
	tokenResponse := ParseJSON(string(respData))
	log.Println("企业微信获取access_token接口返回==>", tokenResponse)
	accessToken := tokenResponse[RedisTokenKey].(string)

	if RedisStat == "ON" {
		log.Println("prepare to set redis key")
		rdb := RedisClient()
		// access_token有效时间为7200秒(2小时)
		set, err := rdb.SetNX(ctx, RedisTokenKey, accessToken, 7000*time.Second).Result()
		log.Println(set)
		if err != nil {
			log.Println(err)
		}
	}
	return accessToken
}

// RedisClient redis客户端
func RedisClient() *redis.Client {
	rdb := redis.NewClient(&redis.Options{
		Addr:     RedisAddr,
		Password: RedisPassword, // no password set
		DB:       0,             // use default DB
	})
	return rdb
}

// PostMsg 推送消息
func PostMsg(postData JSONData, postURL string) string {
	postJSON, _ := json.Marshal(postData)
	log.Println("postJSON ", string(postJSON))
	log.Println("postURL ", postURL)
	msgReq, err := http.NewRequest("POST", postURL, bytes.NewBuffer(postJSON))
	if err != nil {
		log.Println(err)
	}
	msgReq.Header.Set("Content-Type", "application/json")
	client := &http.Client{}
	resp, err := client.Do(msgReq)
	if err != nil {
		log.Fatalln("企业微信发送应用消息接口报错==>", err)
		return ""
	}
	defer msgReq.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	mediaResp := ParseJSON(string(body))
	log.Println("企业微信发送应用消息接口返回==>", mediaResp)
	return string(body)
}

// UploadMedia  上传临时素材并返回mediaId
func UploadMedia(msgType string, req *http.Request, accessToken string) (string, float64) {
	// 企业微信图片上传不能大于2M
	_ = req.ParseMultipartForm(2 << 20)
	imgFile, imgHeader, err := req.FormFile("media")
	log.Printf("文件大小==>%d字节", imgHeader.Size)
	if err != nil {
		log.Fatalln("图片文件出错==>", err)
		// 自定义code无效的图片文件
		return "", 400
	}
	buf := new(bytes.Buffer)
	writer := multipart.NewWriter(buf)
	if createFormFile, err := writer.CreateFormFile("media", imgHeader.Filename); err == nil {
		readAll, _ := io.ReadAll(imgFile)
		createFormFile.Write(readAll)
	}
	writer.Close()

	uploadMediaURL := fmt.Sprintf(UploadMediaAPI, accessToken, msgType)
	log.Println("uploadMediaURL==>", uploadMediaURL)
	newRequest, _ := http.NewRequest("POST", uploadMediaURL, buf)
	newRequest.Header.Set("Content-Type", writer.FormDataContentType())
	log.Println("Content-Type ", writer.FormDataContentType())
	client := &http.Client{}
	resp, err := client.Do(newRequest)
	respData, _ := io.ReadAll(resp.Body)
	mediaResp := ParseJSON(string(respData))
	log.Println("企业微信上传临时素材接口返回==>", mediaResp)
	if err != nil {
		log.Fatalln("上传临时素材出错==>", err)
		return "", mediaResp["errcode"].(float64)
	} else {
		return mediaResp["media_id"].(string), float64(0)
	}
}

// ValidateToken 判断accessToken是否失效
// true-未失效, false-失效需重新获取
func ValidateToken(errcode interface{}) bool {
	codeTyp := reflect.TypeOf(errcode)
	log.Println("errcode的数据类型==>", codeTyp)
	if !codeTyp.Comparable() {
		log.Printf("type is not comparable: %v", codeTyp)
		return true
	}

	// 如果errcode为42001表明token已失效，则清空redis中的token缓存
	// 已知codeType为float64
	if math.Abs(errcode.(float64)-float64(42001)) < 1e-3 {
		if RedisStat == "ON" {
			log.Printf("token已失效，开始删除redis中的key==>%s", RedisTokenKey)
			rdb := RedisClient()
			rdb.Del(ctx, RedisTokenKey)
			log.Printf("删除redis中的key==>%s完毕", RedisTokenKey)
		}
		log.Println("现需重新获取token")
		return false
	}
	return true
}

// GetAccessToken 获取企业微信的access_token
func GetAccessToken() string {
	accessToken := ""
	if RedisStat == "ON" {
		log.Println("尝试从redis获取token")
		rdb := RedisClient()
		value, err := rdb.Get(ctx, RedisTokenKey).Result()
		if err == redis.Nil {
			log.Println("access_token does not exist, need get it from remote API")
		}
		accessToken = value
	}
	if accessToken == "" {
		log.Println("get access_token from remote API")
		accessToken = GetRemoteToken(WecomCid, WecomSecret)
	} else {
		log.Println("get access_token from redis")
	}
	return accessToken
}

// InitJSONData 初始化Json公共部分数据
func InitJSONData(msgType string) JSONData {
	return JSONData{
		ToUser:                 WecomToUID,
		AgentID:                WecomAid,
		MsgType:                msgType,
		DuplicateCheckInterval: 600,
	}
}

// 主函数入口
func main() {
	// 设置日志内容显示文件名和行号
	log.SetFlags(log.LstdFlags | log.Lshortfile)
	wecomChan := func(res http.ResponseWriter, req *http.Request) {
		// 获取token
		accessToken := GetAccessToken()
		// 默认token有效
		tokenValid := true

		_ = req.ParseForm()
		sendkey := req.FormValue("sendkey")
		if sendkey != Sendkey {
			log.Panicln("sendkey 错误，请检查")
		}
		msgContent := req.FormValue("msg")
		msgType := req.FormValue("msg_type")
		log.Println("mes_type=", msgType)
		// 默认mediaId为空
		mediaID := ""
		if msgType != "image" {
			log.Println("消息类型不是图片")
		} else {
			// token有效则跳出循环继续执行，否则重试3次
			for i := 0; i <= 3; i++ {
				var errcode float64
				mediaID, errcode = UploadMedia(msgType, req, accessToken)
				log.Printf("企业微信上传临时素材接口返回的media_id==>[%s], errcode==>[%f]\n", mediaID, errcode)
				tokenValid = ValidateToken(errcode)
				if tokenValid {
					break
				}

				accessToken = GetAccessToken()
			}
		}

		// 准备发送应用消息所需参数
		postData := InitJSONData(msgType)
		postData.Text = Msg{
			Content: msgContent,
		}
		postData.Image = Pic{
			MediaID: mediaID,
		}
		if msgType == "markdown" {
			log.Println("消息类型为markdown")
			postData.Markdown = Markdown{
				Content: msgContent,
			}
		}

		postStatus := ""
		for i := 0; i <= 3; i++ {
			sendMessageURL := fmt.Sprintf(SendMessageAPI, accessToken)
			postStatus = PostMsg(postData, sendMessageURL)
			postResponse := ParseJSON(postStatus)
			errcode := postResponse["errcode"]
			log.Println("发送应用消息接口返回errcode==>", errcode)
			tokenValid = ValidateToken(errcode)
			// token有效则跳出循环继续执行，否则重试3次
			if tokenValid {
				break
			}
			// 刷新token
			accessToken = GetAccessToken()
		}

		res.Header().Set("Content-type", "application/json")
		_, _ = res.Write([]byte(postStatus))
	}
	http.HandleFunc("/wecomchan", wecomChan)
	log.Fatal(http.ListenAndServe(":9090", nil))
}
