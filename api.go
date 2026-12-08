package main

import (
	"encoding/json"
	"fmt"
	"io/ioutil"
	"net/http"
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
	httpClient http.Client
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
	req, err := http.NewRequest("POST", config.agentCheckinUrl(), post_data)
	if err != nil {
		logging.LogMsg(fmt.Sprintf("[fatal] %s", err))
		return err
	}
	str, err := client.Do(req)

	if err != nil {
		logging.LogMsg(fmt.Sprintf("[fatal] %s", err))
		return err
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
	client := r.httpClient
	job_url := config.fetchJobUrl(getSystemUID())
	jreq, err := client.Get(job_url)

	if err != nil || jreq.StatusCode != 200 {
		logging.LogMsg(fmt.Sprintf("Error requesting jobs: %s", err))
		return ""
	}

	j, err := ioutil.ReadAll(jreq.Body)

	if err != nil {
		logging.LogMsg(fmt.Sprintf("Error reading jobs: %s", err))
		return ""
	}

	jreq.Body.Close()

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
	url := config.fetchJobPostbackUrl()
	req, err := http.NewRequest("POST", url, strings.NewReader(string(o)))
	if err != nil {
		logging.LogMsg(fmt.Sprintf("Error building the job report for %s: %s", url, err))
		return
	}
	req.Header.Add("X-Sysward-Uid", getSystemUID())
	resp, err := r.httpClient.Do(req)
	if err != nil {
		logging.LogMsg(fmt.Sprintf("Error posting the job report to %s: %s", url, err))
		return
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		logging.LogMsg(fmt.Sprintf("The job report to %s was answered with status %d", url, resp.StatusCode))
	}
}
