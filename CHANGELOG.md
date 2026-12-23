# Changelog

## [0.2.0](https://github.com/EfraHdz-git/tradingbud/compare/tradingbud-v0.1.0...tradingbud-v0.2.0) (2026-12-23)


### Features

* **auth:** passkey sign-in, invite-only joining and OAuth 2.1 for MCP clients ([2cd17cf](https://github.com/EfraHdz-git/tradingbud/commit/2cd17cffd5506d154edc3c5fca0257d340ea351a))
* CodeTrade foundation and model research ([5a21a6e](https://github.com/EfraHdz-git/tradingbud/commit/5a21a6e805d5213407679c61cb2476feec7ea289))
* **ml:** Capital.com intraday candle fetcher (credentials from git-ignored .env) ([742c1db](https://github.com/EfraHdz-git/tradingbud/commit/742c1db2ad48df0c570540b7c4a305b59d54ed12))
* **ml:** cost-aware trend following on CFDs (round 9): fails ([1deee82](https://github.com/EfraHdz-git/tradingbud/commit/1deee82a0cc7be84f28d1c617661ac927ea5437d))
* **ml:** diversified trend-following backtest (round 7) and results ([52b50df](https://github.com/EfraHdz-git/tradingbud/commit/52b50dff95477de9af27fad497b2ed38c9591fcb))
* **ml:** exit analysis: how trades end, time to stop, MFE before stop-outs ([8901f6b](https://github.com/EfraHdz-git/tradingbud/commit/8901f6bb783aa3957f4ae868003315d388a83b63))
* **ml:** exploratory micro-futures trend following at small account sizes ([e52a900](https://github.com/EfraHdz-git/tradingbud/commit/e52a9006a55cf820c66a4e7fbed46a2700185f78))
* **ml:** Gemini supervised tuning launcher; log arm 3 job ([18e82ae](https://github.com/EfraHdz-git/tradingbud/commit/18e82aee05cc65b8c33888c760edd25b9d651126))
* **ml:** Gemini trader experiment data, reward and evaluation harness ([22d6bed](https://github.com/EfraHdz-git/tradingbud/commit/22d6bed139f592f99b803bdfc0f15531ef3ee1d6))
* **ml:** intraday momentum and NG EIA-day tests (rounds 10-11): no pass ([6d71fae](https://github.com/EfraHdz-git/tradingbud/commit/6d71faec741432857ec2677c1aee5dac03a60cec))
* **ml:** MFE regression experiment (round 8) and eight-round summary ([d7b77bc](https://github.com/EfraHdz-git/tradingbud/commit/d7b77bcea5a787090a2fa35ebfc0793520fcaad1))
* **ml:** NG EMA21 bounce across 7 timeframes (round 15) ([14c673f](https://github.com/EfraHdz-git/tradingbud/commit/14c673f62c6e51412fb7701e85405b998766cd1a))
* **ml:** NY open/close strategies (round 13): no pass; US100 ORB near miss ([8dc7176](https://github.com/EfraHdz-git/tradingbud/commit/8dc71767eafe2a1632978edaba7c88fe467ed944))
* **ml:** per-instrument strategy scan (round 6) and literature notes ([e3ca83e](https://github.com/EfraHdz-git/tradingbud/commit/e3ca83ebf582c04ff74596c8c66af04be4f9a8ab))
* **ml:** reinforcement-tuning reward, pilot launcher and parallel evaluation ([f987b54](https://github.com/EfraHdz-git/tradingbud/commit/f987b54c9a11f007fc186d6e8d2e3e1326e7b14f))
* **ml:** trend following uses real long/short funding from Capital.com where known ([f842588](https://github.com/EfraHdz-git/tradingbud/commit/f842588d64c6a28ace0c340e3a251c1b7f7c42a7))
* **ml:** trend following with real FX funding; rejected on CFDs ([5ee3fb7](https://github.com/EfraHdz-git/tradingbud/commit/5ee3fb7f545bdfb1970958aefb5968085111f357))
* **ml:** yearly forecast for the NG daily EMA21 bounce strategy with Capital.com costs ([b3b7c55](https://github.com/EfraHdz-git/tradingbud/commit/b3b7c55c5c2d4024cd3be6da683b2841ab45e02f))
* per-user broker accounts, encrypted in the database ([10a327b](https://github.com/EfraHdz-git/tradingbud/commit/10a327be4925334b8ca714f25ef5e81b71d695e0))
* TradingBud MCP server (phase 1, step 1): read-only tools ([75d0c70](https://github.com/EfraHdz-git/tradingbud/commit/75d0c706d9c4d5c574f421894483d5631983f2ef))


### Bug Fixes

* label position P&L in the account currency (Capital.com reports upl in account currency) ([ecbffa8](https://github.com/EfraHdz-git/tradingbud/commit/ecbffa840b6b35cb6cbe95252d9dc64d1570ce00))
* **ml:** cap the RL pilot with one epoch; step count is rejected ([53b4c3b](https://github.com/EfraHdz-git/tradingbud/commit/53b4c3bf5f0ed6ccef894b233931434ff151fd81))
* **ml:** keep Gemini answers when an evaluation run stops early; default to global location ([1bff057](https://github.com/EfraHdz-git/tradingbud/commit/1bff057ddfa60ab213dbfe149c393a3dcc59f624))
