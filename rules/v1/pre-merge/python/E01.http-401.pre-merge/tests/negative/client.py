def get_profile(session, url, login):
    refreshed = False
    while True:
        resp = session.get(url, timeout=5)
        if resp.status_code == 401 and not refreshed:
            session.headers["Authorization"] = "Bearer " + login()
            refreshed = True
            continue
        resp.raise_for_status()
        return resp.json()
