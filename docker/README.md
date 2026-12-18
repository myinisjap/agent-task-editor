`no-custom-ca.pem` is intentionally empty. It is the `custom_ca` build secret that `docker-compose.yml` uses when `SSL_CA_CERT_PATH` is unset, so the CA step in the Dockerfiles is a no-op.
