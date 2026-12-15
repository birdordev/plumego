package delivery

const lnmpTrafficDirectory = "/var/log/site-access"

func lnmpTrafficLog(directory string) string {
	return `  log_format plumego_traffic escape=json
    '{"at":"$msec","status":"$status","duration":"$request_time",'
    '"in":"$request_length","out":"$bytes_sent","method":"$request_method",'
    '"uri":"$uri","content_type":"$sent_http_content_type"}';
  access_log ` + directory + `/access.jsonl plumego_traffic;`
}
