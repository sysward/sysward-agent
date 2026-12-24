package main

import (
	"errors"
	"github.com/stretchr/testify/require"
	"io"
	"io/ioutil"
	"net/http"
	"net/http/httptest"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
)

// Job requests must not rely on a previous agent cycle leaving its mock
// reader installed, or fall back to the UID of the machine running the tests.
func useTestUID(t *testing.T) {
	t.Helper()
	previous := fileReader
	t.Cleanup(func() { fileReader = previous })
	reader := new(MockReader)
	reader.On("FileExists", "/opt/sysward/bin/uid").Return(true)
	reader.On("ReadFile", "/opt/sysward/bin/uid").Return([]byte("uid123"), nil)
	fileReader = reader
}

func TestCheckIn(t *testing.T) {
	expected := `{"packages":null,"system_updates":{"regular":0,"security":0},"operating_system":{"name":"","uid":"","version":"","interfaces":null,"hostname":"","cpu_information":{"name":"","count":0},"memory_information":{"total":""}},"sources":null,"installed_packages":null,"group":"","custom_hostname":"","hostname":"","reboot_required":false}`
	Convey("Checking in via the API", t, func(ctx C) {
		handler := func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			body, _ := ioutil.ReadAll(r.Body)
			ctx.So(string(body), ShouldEqual, expected)
			w.WriteHeader(200)
		}
		server := httptest.NewServer(http.HandlerFunc(handler))
		defer server.Close()
		api = SyswardApi{httpClient: http.Client{}}
		c := new(MockConfig)
		c.On("agentCheckinUrl").Return(server.URL)
		config = c

		api.CheckIn(AgentData{})
	})
}

func TestApiJobFailure(t *testing.T) {
	useTestUID(t)
	Convey("Job failure should send the job data to the server", t, func() {
		postedBody := ""
		handler := func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			body, _ := ioutil.ReadAll(r.Body)
			postedBody = string(body)
			w.WriteHeader(200)
		}
		server := httptest.NewServer(http.HandlerFunc(handler))
		defer server.Close()
		api = SyswardApi{httpClient: http.Client{}}
		c := new(MockConfig)
		c.On("fetchJobPostbackUrl").Return(server.URL)
		config = c
		api.JobFailure(Job{JobId: 1}, "failed")

		c.Mock.AssertExpectations(t)
		So(postedBody, ShouldEqual, `{"job_id":1,"status":"failure","error_message":"failed"}`)
	})
}

func TestApiJobPostBack(t *testing.T) {
	useTestUID(t)
	Convey("Accepting a job post back", t, func() {
		postedBody := ""
		handler := func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			body, _ := ioutil.ReadAll(r.Body)
			postedBody = string(body)
			w.WriteHeader(200)
		}
		server := httptest.NewServer(http.HandlerFunc(handler))
		defer server.Close()
		api = SyswardApi{httpClient: http.Client{}}
		c := new(MockConfig)
		c.On("fetchJobPostbackUrl").Return(server.URL)
		config = c
		api.JobPostBack(Job{JobId: 1})
		c.Mock.AssertExpectations(t)
		So(postedBody, ShouldEqual, `{"job_id":1,"status":"success"}`)
		server.Close()
	})
}

func TestApiCheckIn(t *testing.T) {
	useTestUID(t)
	Convey("Geting a succesful a list of jobs", t, func() {
		handler := func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, "[]")
		}
		server := httptest.NewServer(http.HandlerFunc(handler))
		defer server.Close()
		api = SyswardApi{httpClient: http.Client{}}
		c := new(MockConfig)
		c.On("fetchJobUrl", getSystemUID()).Return(server.URL)
		config = c

		So(api.GetJobs(), ShouldEqual, "[]")
		c.Mock.AssertExpectations(t)
		server.Close()
	})

	Convey("Getting a list of jobs errors out", t, func() {
		handler := func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(500)
			io.WriteString(w, "[]")
		}
		server := httptest.NewServer(http.HandlerFunc(handler))
		defer server.Close()
		api = SyswardApi{httpClient: http.Client{}}
		c := new(MockConfig)
		c.On("fetchJobUrl", getSystemUID()).Return(server.URL)
		config = c

		So(api.GetJobs(), ShouldEqual, "")
		c.Mock.AssertExpectations(t)
		server.Close()
	})

	Convey("Getting a list of jobs gives invalid body", t, func() {
		handler := func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
		}
		server := httptest.NewServer(http.HandlerFunc(handler))
		defer server.Close()
		api = SyswardApi{httpClient: http.Client{}}
		c := new(MockConfig)
		c.On("fetchJobUrl", getSystemUID()).Return(server.URL)
		config = c

		So(api.GetJobs(), ShouldEqual, "")
		c.Mock.AssertExpectations(t)
		server.Close()

	})

}

// A report that cannot be delivered is logged, and the run goes on: for a
// restart the system has already been told to go down.
func TestAJobReportThatCannotBeDeliveredDoesNotStopTheRun(t *testing.T) {
	useTestUID(t)
	oldAPI, oldConfig := api, config
	defer func() { api, config = oldAPI, oldConfig }()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := server.URL
	server.Close() // nothing listens there now
	real := SyswardApi{httpClient: http.Client{}}
	c := new(MockConfig)
	c.On("fetchJobPostbackUrl").Return(url)
	config = c
	require.NotPanics(t, func() {
		real.JobPostBack(Job{JobId: 1})
		real.JobFailure(Job{JobId: 2}, "failed")
		real.JobSkipped(Job{JobId: 3}, rebootNotNeeded)
	})
}

// The report's address carries the API key, and a request error quotes the
// address. What is logged is the cause alone.
func TestARequestErrorIsLoggedWithoutItsAddress(t *testing.T) {
	_, err := http.Get("http://127.0.0.1:1/api/v1/postback?api_key=SECRET-KEY")
	require.Error(t, err)
	require.Contains(t, err.Error(), "SECRET-KEY", "net/http does quote the address")
	require.NotContains(t, withoutAddress(err), "SECRET-KEY")
	require.NotContains(t, withoutAddress(err), "api_key")
	require.NotEmpty(t, withoutAddress(err))
	require.Equal(t, "the request could not be made", withoutAddress(errors.New("http://x/?api_key=SECRET-KEY failed")))
}

func TestApiJobSkipped(t *testing.T) {
	useTestUID(t)
	oldAPI, oldConfig := api, config
	defer func() { api, config = oldAPI, oldConfig }()
	posted := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := ioutil.ReadAll(r.Body)
		posted = string(body)
	}))
	defer server.Close()
	c := new(MockConfig)
	c.On("fetchJobPostbackUrl").Return(server.URL)
	config = c
	SyswardApi{httpClient: http.Client{}}.JobSkipped(Job{JobId: 4}, rebootNotNeeded)
	require.Equal(t, `{"job_id":4,"status":"skipped","error_message":"the host does not need a restart"}`, posted)
}
