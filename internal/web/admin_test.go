package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/enginetest"
	"github.com/pcmerc/extractor-tractor/internal/mail"
	"github.com/pcmerc/extractor-tractor/internal/mailtest"
)

// makeAdmin does what the command line does.
func (a *app) makeAdmin(name string) *client {
	a.t.Helper()
	c := a.user(name)
	user, err := a.store.UserByName(a.t.Context(), name)
	if err == nil {
		err = a.store.SetAdmin(a.t.Context(), user.ID, true)
	}
	if err != nil {
		a.t.Fatal(err)
	}
	return c
}

// add uploads a song, waits until it is done and returns its ID.
func (c *client) add(name string) string {
	c.app.t.Helper()
	_, job := c.upload(enginetest.Song(c.app.t, "wav"), name)
	return c.wait(job.ID).ID
}

func TestAdminPagesAreForAdmins(t *testing.T) {
	a := start(t, enginetest.New(t, enginetest.Works), func(c *Config) { c.Registration = RegistrationInvite })
	a.makeAdmin("root")
	c := a.user("alice")
	number := 0
	for _, pattern := range a.server.patterns {
		method, path, _ := strings.Cut(pattern, " ")
		if !strings.HasPrefix(path, "/api/admin") {
			continue
		}
		number++
		path = regexp.MustCompile(`{\w+}`).ReplaceAllString(strings.Replace(path, "{file}", "drums.mp3", 1), "alice")
		if status, reply := c.json(method, path, map[string]any{}); status != http.StatusNotFound || reply["message"] != "There is nothing here." {
			t.Errorf("%s: got %d %v", pattern, status, reply)
		}
	}
	if number < 14 {
		t.Errorf("found only %d patterns", number)
	}
	if _, info := c.json("GET", "/api/session", nil); info["admin"] != false {
		t.Errorf("got %v", info)
	}
}

func TestReportedSong(t *testing.T) {
	inbox := mailtest.New(t, nil)
	sender, _ := mail.New(mail.Config{Server: "smtp://" + inbox.Address, From: "stems@example.com"})
	a := start(t, enginetest.New(t, enginetest.Works), func(c *Config) {
		c.Sharing, c.Mail, c.PublicURL = SharingAnyone, sender, strings.Replace(c.PublicURL, "127.0.0.1", "localhost", 1)
	})
	a.url = a.server.origin()
	root, alice, visitor := a.makeAdmin("root"), a.user("alice"), a.client()
	for name, address := range map[string]string{"root": "root@example.com", "alice": "alice@example.com"} {
		user, _ := a.store.UserByName(t.Context(), name)
		token, _ := a.store.CreateToken(t.Context(), user.ID, "email", address, time.Hour)
		a.store.ConfirmEmail(t.Context(), token)
	}
	song := func(title string) (id, link string) {
		t.Helper()
		id = alice.add(title)
		_, reply := alice.json("POST", "/api/jobs/"+id+"/share", nil)
		_, secret, ok := strings.Cut(reply["link"].(string), "/#/shared/")
		if !ok {
			t.Fatalf("got %v", reply)
		}
		return id, "/api/shared/" + secret
	}
	id, link := song("Moonshine.mp3")
	other, _ := song("Private.mp3")
	open := func(id string) (statuses [2]int) {
		statuses[0], _ = root.json("GET", "/api/admin/songs/"+id, nil)
		statuses[1], _, _ = root.send("GET", "/api/admin/songs/"+id+"/stems/drums.mp3", nil, nil)
		return statuses
	}
	closed, opened := [2]int{404, 404}, [2]int{200, 200}
	if got := open(id); got != closed {
		t.Errorf("before a report: got %v", got)
	}

	if status, _ := visitor.json("POST", link+"/report", map[string]any{"reason": "boring"}); status != http.StatusBadRequest {
		t.Errorf("unknown reason: got %d", status)
	}
	if status, _ := visitor.json("POST", "/api/shared/guess/report", map[string]any{"reason": "other"}); status != http.StatusNotFound {
		t.Errorf("unknown link: got %d", status)
	}
	if status, _ := visitor.json("POST", link+"/report", map[string]any{"reason": "copyright", "text": "My song.\n\n\x00Please\u202e remove it.", "contact": "band@\nexample.com"}); status != http.StatusNoContent {
		t.Fatalf("got %d", status)
	}
	a.user("bob").json("POST", link+"/report", map[string]any{"reason": "other"})
	if message := inbox.Wait(t, 1); message.To != "root@example.com" || !strings.Contains(message.Text, a.url+"/#/admin") || strings.Contains(message.Text, "Moonshine") {
		t.Errorf("got %+v", message)
	}

	if _, info := root.json("GET", "/api/session", nil); info["admin"] != true || info["reported"] != 1.0 {
		t.Errorf("got %v", info)
	}
	_, view := root.json("GET", "/api/admin", nil)
	songs := view["reports"].([]any)
	if len(songs) != 1 || view["users"] != 3.0 || view["songs"] != 2.0 {
		t.Fatalf("got %v", view)
	}
	reported := songs[0].(map[string]any)
	reports := reported["reports"].([]any)
	first := reports[0].(map[string]any)
	if reported["id"] != id || reported["title"] != "Moonshine" || reported["owner"] != "alice" || reported["shared"] != true || len(reports) != 2 ||
		first["text"] != "My song.\nPlease remove it." || first["contact"] != "band@ example.com" || first["reporter"] != nil || reports[1].(map[string]any)["reporter"] != "bob" {
		t.Errorf("got %v", reported)
	}
	if got := open(id); got != opened {
		t.Errorf("while there is a report: got %v", got)
	}
	if got := open(other); got != closed {
		t.Errorf("a song without a report: got %v", got)
	}
	_, details := root.json("GET", "/api/admin/songs/"+id, nil)
	if details["practice"] != nil {
		t.Errorf("an admin sees how alice practises: %v", details)
	}
	act := func(id, what string) int {
		status, _ := root.json("POST", "/api/admin/songs/"+id+"/"+what, nil)
		return status
	}
	for _, what := range []string{"dismiss", "bar", "delete"} {
		if status := act(other, what); status != http.StatusNotFound {
			t.Errorf("%s without a report: got %d", what, status)
		}
	}

	if status := act(id, "dismiss"); status != http.StatusNoContent {
		t.Errorf("dismiss: got %d", status)
	}
	if got := open(id); got != closed {
		t.Errorf("after dismissing: got %v", got)
	}
	if status, _ := visitor.json("GET", link, nil); status != http.StatusOK {
		t.Errorf("the link ended: %d", status)
	}
	visitor.json("POST", link+"/report", map[string]any{"reason": "private"})
	if status := act(id, "bar"); status != http.StatusNoContent {
		t.Errorf("bar: got %d", status)
	}
	if status, _ := visitor.json("GET", link, nil); status != http.StatusNotFound {
		t.Errorf("the link goes on: %d", status)
	}
	if status, reply := alice.json("POST", "/api/jobs/"+id+"/share", nil); status != http.StatusForbidden || reply["error"] != "barred" {
		t.Errorf("shared again: got %d %v", status, reply)
	}
	if message := inbox.Wait(t, 2); message.To != "alice@example.com" || !strings.Contains(message.Text, "The link to “Moonshine” was ended") || strings.Contains(message.Text, "band@") {
		t.Errorf("got %+v", message)
	}

	id, link = song("Another.mp3")
	visitor.json("POST", link+"/report", map[string]any{"reason": "illegal"})
	if status := act(id, "delete"); status != http.StatusNoContent {
		t.Errorf("delete: got %d", status)
	}
	if status, _ := alice.json("GET", "/api/jobs/"+id, nil); status != http.StatusNotFound {
		t.Errorf("the song is still there: %d", status)
	}
	inbox.Wait(t, 3)
	_, info := alice.json("GET", "/api/session", nil)
	if notices := info["notices"].([]any); len(notices) != 2 || !strings.Contains(fmt.Sprint(notices[0]), "“Another” was deleted") {
		t.Errorf("got %v", notices)
	}
	alice.json("DELETE", "/api/notices", nil)
	if _, info := alice.json("GET", "/api/session", nil); info["notices"] != nil {
		t.Errorf("got %v", info["notices"])
	}

	// One visitor can't bury the admins in reports.
	_, link = song("Popular.mp3")
	last := 0
	for range 6 {
		last, _ = visitor.json("POST", link+"/report", map[string]any{"reason": "other"})
	}
	if last != http.StatusTooManyRequests {
		t.Errorf("many reports: got %d", last)
	}
	if got := inbox.Messages(); len(got) != 3 {
		t.Errorf("%d messages: %+v", len(got), got)
	}
}

func TestAdminAccounts(t *testing.T) {
	a := start(t, enginetest.New(t, enginetest.Works), nil)
	a.server.signIn, a.server.signInUser = newLimiter(1000, time.Millisecond), newLimiter(1000, time.Millisecond)
	root, alice := a.makeAdmin("root"), a.user("alice")
	a.makeAdmin("second")
	alice.add("Secret title.mp3")
	_, body, _ := root.send("GET", "/api/admin/users?search=ALI", nil, nil)
	if strings.Contains(string(body), "Secret title") {
		t.Errorf("an admin sees what alice has: %s", body)
	}
	_, view := root.json("GET", "/api/admin/users?search=ALI", nil)
	users := view["users"].([]any)
	if len(users) != 1 {
		t.Fatalf("got %v", view)
	}
	if user := users[0].(map[string]any); user["name"] != "alice" || user["songs"] != 1.0 || user["bytes"].(float64) < 100 || user["seen"] == nil || user["blocked"] != false {
		t.Errorf("got %v", user)
	}

	post := func(name, what, password string) (int, map[string]any) {
		var body any
		if password != "" {
			body = map[string]any{"password": password}
		}
		return root.json("POST", "/api/admin/users/"+name+"/"+what, body)
	}
	for _, name := range []string{"root", "second"} {
		for _, what := range []string{"block", "unblock", "link", "delete"} {
			if status, reply := post(name, what, password); status != http.StatusForbidden || reply["error"] != "admin" {
				t.Errorf("%s %s: got %d %v", what, name, status, reply)
			}
		}
	}
	if status, _ := post("nobody", "block", ""); status != http.StatusNotFound {
		t.Errorf("nobody: got %d", status)
	}
	for _, what := range []string{"link", "delete"} {
		if status, _ := post("alice", what, "wrong"); status != http.StatusForbidden {
			t.Errorf("%s without the password: got %d", what, status)
		}
	}

	_, reply := post("alice", "link", password)
	_, token, _ := strings.Cut(fmt.Sprint(reply["link"]), "/#/reset/")
	const next = "harrow barn accordion"
	c := a.client()
	if status, _ := c.json("POST", "/api/reset", map[string]any{"token": token, "password": next}); status != http.StatusNoContent {
		t.Errorf("the link: got %d", status)
	}
	if reply := alice.login("alice", next); !strings.Contains(fmt.Sprint(reply["notices"]), "made a link") {
		t.Errorf("alice doesn't hear about it: %v", reply)
	}

	if status, _ := post("alice", "block", ""); status != http.StatusNoContent || alice.signedIn() {
		t.Errorf("block: got %d", status)
	}
	if status, _ := post("alice", "link", password); status != http.StatusConflict {
		t.Errorf("a link for a blocked account: got %d", status)
	}
	post("alice", "unblock", "")
	alice.login("alice", next)
	before, _ := a.store.JobIDs(t.Context())
	if status, _ := post("alice", "delete", password); status != http.StatusNoContent || alice.signedIn() {
		t.Errorf("delete: got %d", status)
	}
	if after, _ := a.store.JobIDs(t.Context()); len(before) != 1 || len(after) != 0 {
		t.Errorf("songs: %v, then %v", before, after)
	}
}

func TestInvitesOnTheAdminPage(t *testing.T) {
	a := start(t, enginetest.New(t, enginetest.Works), func(c *Config) { c.Registration = RegistrationInvite })
	root := a.makeAdmin("root")
	list := func() (invites []any) {
		_, body, _ := root.send("GET", "/api/admin/invites", nil, nil)
		if err := json.Unmarshal(body, &invites); err != nil {
			t.Fatal(err)
		}
		return invites
	}
	before := len(list())
	if status, _ := root.json("POST", "/api/admin/invites", map[string]any{"note": "x", "days": 1000}); status != http.StatusBadRequest {
		t.Errorf("too long: got %d", status)
	}
	_, reply := root.json("POST", "/api/admin/invites", map[string]any{"note": "For\nanna", "days": 7})
	invites := list()
	invite := invites[0].(map[string]any)
	if len(invites) != before+1 || invite["note"] != "For anna" || invite["used"] != nil || strings.Contains(fmt.Sprint(invites), reply["code"].(string)) {
		t.Fatalf("got %v", invites)
	}
	if status, _ := a.client().json("POST", "/api/register", map[string]any{"username": "anna", "password": password, "invite": reply["code"], "agreed": true}); status != http.StatusCreated && status != http.StatusOK {
		t.Errorf("register: got %d", status)
	}
	if status, _ := root.json("DELETE", "/api/admin/invites/"+invite["id"].(string), nil); status != http.StatusNotFound {
		t.Errorf("delete a used invite: got %d", status)
	}
	root.json("POST", "/api/admin/invites", map[string]any{"days": 7})
	if status, _ := root.json("DELETE", "/api/admin/invites/"+list()[0].(map[string]any)["id"].(string), nil); status != http.StatusNoContent {
		t.Errorf("delete: got %d", status)
	}
	if got := len(list()); got != before+1 {
		t.Errorf("%d invites", got)
	}
}
