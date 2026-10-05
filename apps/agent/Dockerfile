# Build context is the repo root (see deploy/docker-compose.yml).
FROM node:26-slim AS base
RUN npm install -g pnpm@12
WORKDIR /app

FROM base AS build
COPY package.json pnpm-workspace.yaml pnpm-lock.yaml* tsconfig.base.json ./
COPY apps/agent/package.json apps/agent/
RUN pnpm install --frozen-lockfile
COPY apps/agent apps/agent
RUN pnpm --filter @neopoke/agent build
RUN pnpm --filter @neopoke/agent --prod deploy /out

FROM node:26-slim AS runtime
ARG GIT_SHA=unknown
ENV GIT_SHA=$GIT_SHA NODE_ENV=production
WORKDIR /app
COPY --from=build /out .
COPY --from=build /app/apps/agent/dist ./dist
USER node
EXPOSE 3000
CMD ["node", "dist/index.js"]
