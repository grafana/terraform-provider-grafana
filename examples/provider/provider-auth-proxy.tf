provider "grafana" {
  url  = "https://grafana.example.com/"
  auth = "anonymous" // The proxy identifies the user to Grafana

  // Client certificate checked by the proxy
  tls_cert = "/path/to/client.crt"
  tls_key  = "/path/to/client.key"

  auth_proxy_session = true
}
