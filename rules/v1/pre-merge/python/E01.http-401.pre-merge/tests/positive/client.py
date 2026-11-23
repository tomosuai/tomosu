def get_profile(session, url, login):
    while True:  # expect-finding
        resp = session.get(url, timeout=5)
        if resp.status_code == 401:
            session.headers["Authorization"] = "Bearer " + login()
            continue
        return resp.json()
