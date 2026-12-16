FROM mcr.microsoft.com/playwright:v1.50.0-noble

WORKDIR /app
COPY package.json ./
RUN npm install --omit=dev
COPY src ./src

ENV EXECUTOR_HEADLESS=true
ENV EXECUTOR_PLATFORMS=xiaohongshu,douyin,wechat_channels

CMD ["node", "src/index.mjs"]
