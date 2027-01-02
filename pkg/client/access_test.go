package client

import (
	"net/http"
	"testing"
)

func TestAccessCookieScope(t *testing.T) {
	api, err := New("https://cloudlet.localhost")
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{"", "a\nb", "a;b", "a b"} {
		if api.SetAccessToken(input) == nil {
			t.Fatal("接受无效的 Access 值")
		}
	}
	if err := api.SetAccessToken("abc.def.ghi"); err != nil {
		t.Fatal(err)
	}
	if err := api.SetSessionCookie("cloudlet_dev_session=xyz"); err != nil {
		t.Fatal(err)
	}
	for _, origin := range []string{"https://cloudlet.localhost", "http://cloudlet.localhost", "https://other.localhost"} {
		req, err := http.NewRequest("GET", origin+"/api/v1/projects", nil)
		if err != nil {
			t.Fatal(err)
		}
		err = api.addSessionCookie(t.Context(), req)
		if origin != "https://cloudlet.localhost" {
			if err == nil || len(req.Cookies()) != 0 {
				t.Fatal("认证信息离开配置的来源")
			}
		} else if err != nil || len(req.Cookies()) != 2 {
			t.Errorf("会话和 Access 需要同时发送: %v", err)
		}
	}
}
