# Phase 1 placeholder: a static page behind nginx so the compose stack has
# all four services wired up. Phase 4 replaces this with a real Vite +
# React + TypeScript build (multi-stage: node build -> nginx serve).
FROM nginx:1.27-alpine

COPY public/ /usr/share/nginx/html/
