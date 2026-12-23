FROM node:26-alpine AS builder
ARG INSECURE_SKIP_SSL_VERIFY=false
WORKDIR /app
COPY package*.json ./
# Optional corporate CA (SSL_CA_CERT_PATH via compose's custom_ca build secret).
RUN --mount=type=secret,id=custom_ca,required=false \
    if [ "$INSECURE_SKIP_SSL_VERIFY" = "true" ]; then npm config set strict-ssl false; fi && \
    if [ -s /run/secrets/custom_ca ]; then export NODE_EXTRA_CA_CERTS=/run/secrets/custom_ca; fi && \
    npm ci
COPY . .
RUN npm run build

FROM nginx:alpine
COPY --from=builder /app/dist /usr/share/nginx/html
COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY nginx-security-headers.conf /etc/nginx/snippets/security-headers.conf
EXPOSE 80
