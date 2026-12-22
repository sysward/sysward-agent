package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/ioutil"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/sysward/sysward-agent/logging"
)

type WebApi interface {
	JobPostBack(Job)
	JobFailure(Job, string)
	JobSkipped(Job, string)
	GetJobs() string
	CheckIn(AgentData) error
}

type SyswardApi struct {
	observation *jobObservation
	httpClient  http.Client
}

func (r SyswardApi) CheckIn(agentData AgentData) error {
	client := r.httpClient
	logging.LogMsg("building json - start")
	o, err := agentData.ToJson()
	if err != nil {
		logging.LogMsg(fmt.Sprintf("[fatal] %s", err))
		return err
	}
	logging.LogMsg("building json - finish")
	logging.LogMsg("posting to api - start")
	if os.Getenv("DEBUG") == "true" {
		formatted_output, _ := json.MarshalIndent(o, "", "\t")
		fmt.Println(string(formatted_output))
	}
	post_data := strings.NewReader(o)
	// The address carries the API key in its query string, and the errors of
	// net/http quote the address: neither the log nor the caller gets it.
	req, err := http.NewRequest("POST", config.agentCheckinUrl(), post_data)
	if err != nil {
		logging.LogMsg(fmt.Sprintf("[fatal] %s", withoutAddress(err)))
		return errors.New("check-in failed: " + withoutAddress(err))
	}
	str, err := client.Do(req)

	if err != nil {
		logging.LogMsg(fmt.Sprintf("[fatal] %s", withoutAddress(err)))
		return errors.New("check-in failed: " + withoutAddress(err))
	}
	defer str.Body.Close()
	if str.StatusCode < http.StatusOK || str.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("check-in returned %s", str.Status)
	}
	logging.LogMsg(string(str.Status))
	logging.LogMsg("posting to api - finish")
	return nil
}

func (r SyswardApi) GetJobs() string {
	if r.observation != nil {
		*r.observation = jobObservation{}
	}
	client := r.httpClient
	job_url := config.fetchJobUrl(getSystemUID())
	jreq, err := client.Get(job_url)

	if err == nil {
		defer jreq.Body.Close()
	}
	if err != nil || jreq.StatusCode != 200 {
		if err != nil {
			logging.LogMsg("Error requesting jobs: " + withoutAddress(err))
		} else {
			logging.LogMsg(fmt.Sprintf("Error requesting jobs: status %d", jreq.StatusCode))
		}
		return ""
	}

	j, err := ioutil.ReadAll(jreq.Body)

	if err != nil {
		logging.LogMsg(fmt.Sprintf("Error reading jobs: %s", err))
		return ""
	}

	if r.observation != nil && jreq.Request != nil && jreq.Request.URL != nil && jreq.Request.URL.Host == config.Config().Host {
		r.observation.transport = observedTLS(jreq.TLS)
		if jreq.Request.Response == nil {
			r.observation.observeCertificate(jreq.Request.URL.Hostname(), jreq.TLS)
		}
	}
	return string(j)
}

func (r SyswardApi) JobFailure(job Job, error_string string) {
	logging.LogMsg("Posting job FAIL")
	r.postJobResult(struct {
		JobId        int    `json:"job_id"`
		Status       string `json:"status"`
		ErrorMessage string `json:"error_message"`
	}{job.JobId, "failure", error_string})
}

func (r SyswardApi) JobPostBack(job Job) {
	r.postJobResult(struct {
		JobId  int    `json:"job_id"`
		Status string `json:"status"`
	}{job.JobId, "success"})
}

// JobSkipped reports a job the agent decided not to run, with the reason. It
// is only used for a restart the host turned out not to need.
func (r SyswardApi) JobSkipped(job Job, reason string) {
	r.postJobResult(struct {
		JobId        int    `json:"job_id"`
		Status       string `json:"status"`
		ErrorMessage string `json:"error_message"`
	}{job.JobId, "skipped", reason})
}

// postJobResult sends a job's result. A result that cannot be delivered is
// logged and the run goes on: the work is already done (for a restart, the
// system has already been told to go down), and the rest of the run, the
// check-in above all, is still worth doing.
func (r SyswardApi) postJobResult(data interface{}) {
	o, err := json.Marshal(data)
	if err != nil {
		panic(err)
	}
	// The address carries the API key in its query string, and the errors of
	// net/http quote the address: neither goes to the log.
	req, err := http.NewRequest("POST", config.fetchJobPostbackUrl(), strings.NewReader(string(o)))
	if err != nil {
		logging.LogMsg("Error building the job report: " + withoutAddress(err))
		return
	}
	req.Header.Add("X-Sysward-Uid", getSystemUID())
	resp, err := r.httpClient.Do(req)
	if err != nil {
		logging.LogMsg("Error posting the job report: " + withoutAddress(err))
		return
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		logging.LogMsg(fmt.Sprintf("The job report was answered with status %d", resp.StatusCode))
	}
}

// withoutAddress is the cause of a request error without the address it was
// for: *url.Error prints the whole address, query string included.
func withoutAddress(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		return ue.Err.Error()
	}
	return "the request could not be made"
}
