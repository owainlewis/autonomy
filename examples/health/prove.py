import argparse, hashlib, json, pathlib, socket, sqlite3, subprocess, sys, tempfile, threading, time
from http.server import HTTPServer, BaseHTTPRequestHandler
from contextlib import closing

parser=argparse.ArgumentParser(description="Prove local alert delivery using a disposable real scheduler and loopback receivers.")
parser.add_argument("--binary",required=True)
args=parser.parse_args()
with tempfile.TemporaryDirectory(prefix="autonomy-health-proof-") as temporary_root:
    root=pathlib.Path(temporary_root); binary=pathlib.Path(args.binary).resolve(strict=True); source=pathlib.Path(__file__).resolve().parents[2]
    db=root/"fixture.sqlite"; state=root/"notify.sqlite"; receipts=[]; logs=[]; children=[]
    def port():
        with socket.socket() as s:
            s.bind(("127.0.0.1",0)); return s.getsockname()[1]
    app_port=port()
    config=root/"config.json"
    config.write_text(json.dumps({"executors":{"fixture":{"path":"/usr/bin/printf","args":["%s","synthetic success"],"dir":str(root),"timeout_seconds":2,"environment":[]}}}))
    def start_app():
        f=open(root/"app.log","a")
        p=subprocess.Popen([str(binary),"-db",str(db),"-config",str(config),"-listen",f"127.0.0.1:{app_port}"],stdout=f,stderr=f)
        children.append(p); f.close()
        end=time.monotonic()+5
        while time.monotonic()<end:
            if p.poll() is not None: raise RuntimeError("app exited")
            try:
                with socket.create_connection(("127.0.0.1",app_port), timeout=.2): return p
            except OSError: time.sleep(.05)
        raise RuntimeError("app not listening")
    def stop_app(p):
        p.terminate(); assert p.wait(timeout=6)==0
        assert p.poll() is not None
    def query(q,args=()):
        with closing(sqlite3.connect(db)) as c:return c.execute(q,args).fetchall()
    def mutate(q,args=()):
        with closing(sqlite3.connect(db)) as c:
            c.execute(q,args); c.commit()
    def wait_count(n):
        end=time.monotonic()+6
        while time.monotonic()<end:
            rows=query("SELECT id,status,scheduled_for,started FROM runs ORDER BY started,id")
            if len(rows)>=n and all(r[1]=="succeeded" for r in rows):return rows
            time.sleep(.1)
        raise RuntimeError(f"expected {n} successful real receipts, got {rows}")
    def poll(st, receiver_port):
        result=subprocess.run([sys.executable,str(source/"examples/health/notify.py"),"--binary",str(binary),"--db",str(db),"--state",str(st),"--receiver",f"http://127.0.0.1:{receiver_port}/alerts","--grace-seconds","2"],capture_output=True,text=True)
        logs.append({"state":st.name,"code":result.returncode,"stdout":result.stdout,"stderr":result.stderr})
        return result.returncode
    def state_row(st):
        with closing(sqlite3.connect(st)) as c:return c.execute("SELECT key,state,recovery FROM alerts").fetchall()
    def receiver(p=None, drop=False):
        items=[]
        class H(BaseHTTPRequestHandler):
            def log_message(self,*args):pass
            def do_POST(self):
                assert self.path=="/alerts"
                data=json.loads(self.rfile.read(int(self.headers["Content-Length"])))
                items.append(data)
                assert self.headers["Idempotency-Key"]==data["key"]
                if drop:
                    self.connection.shutdown(socket.SHUT_RDWR);self.connection.close()
                else:
                    self.send_response(204);self.end_headers()
        server=HTTPServer(("127.0.0.1",p or 0),H)
        thread=threading.Thread(target=server.serve_forever,daemon=True);thread.start()
        return server,items
    servers=[]
    try:
        app=start_app();stop_app(app)
        mutate("INSERT INTO systems VALUES('fixture-system','Fixture','Synthetic proof','')")
        due=int(time.time())+1
        mutate("INSERT INTO loops(id,system_id,name,trigger,interval_min,executor,definition,authority,evaluation,enabled,dry,next_run,version) VALUES('fixture-loop','fixture-system','Synthetic receipt loop','schedule',1,'fixture','','','',1,0,?,1)",(due,))
        app=start_app(); first=wait_count(1); stop_app(app)
        server,items=receiver();servers.append(server); receiver_port=server.server_port
        assert poll(state,receiver_port)==0 and len(items)==0
        # Only change the synthetic fixture's due time; the actual scheduler is stopped.
        due=int(time.time())+1; mutate("UPDATE loops SET next_run=? WHERE id='fixture-loop'",(due,))
        while int(time.time())<=due+2:time.sleep(.1)
        before=hashlib.sha256(db.read_bytes()).hexdigest()
        assert app.poll() is not None
        assert poll(state,receiver_port)==1 and len(items)==1
        assert items[0]["code"]=="overdue" and items[0]["last_execution_success"]["id"]==first[0][0]
        assert poll(state,receiver_port)==1 and len(items)==1
        assert hashlib.sha256(db.read_bytes()).hexdigest()==before
        # Connection failed before any HTTP send: retry same alert once when receiver returns.
        refuse_port=port(); retry_state=root/"retry.sqlite"
        assert poll(retry_state,refuse_port)==2 and state_row(retry_state)[0][1]=="pending"
        retry_server,retry_items=receiver(refuse_port);servers.append(retry_server)
        assert poll(retry_state,refuse_port)==1 and len(retry_items)==1
        assert poll(retry_state,refuse_port)==1 and len(retry_items)==1
        # Receiver accepted bytes but response is unknown. Never auto-resend.
        drop_server,drop_items=receiver(drop=True);servers.append(drop_server)
        unknown_state=root/"unknown.sqlite"
        assert poll(unknown_state,drop_server.server_port)==2 and len(drop_items)==1
        assert state_row(unknown_state)[0][1]=="uncertain"
        assert poll(unknown_state,drop_server.server_port)==2 and len(drop_items)==1
        # A pre-send refusal that recovers before delivery must not stay stuck.
        unsent_state=root/"unsent.sqlite"; unsent_port=port()
        assert poll(unsent_state,unsent_port)==2 and state_row(unsent_state)[0][1]=="pending"
        # Existing overdue occurrence must remain active after late admission.
        app=start_app(); late=wait_count(2); stop_app(app)
        assert poll(state,receiver_port)==1 and len(items)==1 and state_row(state)[0][2] is None
        # Advance only fixture due time instead of waiting a minute; actual scheduler handles it.
        mutate("UPDATE loops SET next_run=? WHERE id='fixture-loop'",(int(time.time())+1,))
        app=start_app(); recovered=wait_count(3); stop_app(app)
        assert poll(state,receiver_port)==0 and len(items)==1
        recovery=json.loads(state_row(state)[0][2])
        assert recovery["receipt"]["id"]==recovered[-1][0] and recovery["verified_effect"] is None
        assert poll(state,receiver_port)==0 and len(items)==1
        assert poll(unsent_state,unsent_port)==0 and state_row(unsent_state)[0][1]=="resolved-unsent"
        assert poll(unknown_state,drop_server.server_port)==2 and len(drop_items)==1
        assert state_row(unknown_state)[0][1]=="uncertain"
        # Two independent watchdog-wide unreadable episodes, each observed twice.
        # Renaming only the stopped, private fixture does not touch any real DB.
        missing_server,missing_items=receiver();servers.append(missing_server)
        missing_state=root/"missing.sqlite"; saved_db=root/"temporarily-unavailable.sqlite"
        for episode in range(2):
            db.rename(saved_db)
            try:
                assert poll(missing_state,missing_server.server_port)==2
                assert poll(missing_state,missing_server.server_port)==2
                assert len(missing_items)==episode+1
            finally:
                saved_db.rename(db)
            assert poll(missing_state,missing_server.server_port)==0
        assert missing_items[0]["key"]!=missing_items[1]["key"]
        # Loop sentinel identity is constant in the watchdog report, but separate
        # proved recoveries delimit separately actionable episodes.
        sentinel_server,sentinel_items=receiver();servers.append(sentinel_server)
        sentinel_state=root/"sentinel.sqlite"
        for episode in range(2):
            mutate("UPDATE loops SET next_run=NULL WHERE id='fixture-loop'")
            assert poll(sentinel_state,sentinel_server.server_port)==2
            assert poll(sentinel_state,sentinel_server.server_port)==2
            assert len(sentinel_items)==episode+1
            mutate("UPDATE loops SET next_run=? WHERE id='fixture-loop'",(int(time.time())+1,))
            app=start_app(); wait_count(4+episode); stop_app(app)
            assert poll(sentinel_state,sentinel_server.server_port)==0
        assert sentinel_items[0]["source_key"]==sentinel_items[1]["source_key"]
        assert sentinel_items[0]["key"]!=sentinel_items[1]["key"]
        result={"scheduler_pid_stopped":app.pid,"receipts":recovered,"alert":items[0],
            "delivered_alerts":len(items),"retry_delivered":len(retry_items),
            "uncertain_receiver_received":len(drop_items),"recovery":recovery,"pending_recovered":"resolved-unsent",
            "unknown_episode_deliveries":len(missing_items),
            "sentinel_episode_deliveries":len(sentinel_items),"checks":logs}
        (root/"proof-result.json").write_text(json.dumps(result,indent=2))
        print(json.dumps(result,indent=2))
    finally:
        for proc in children:
            if proc.poll() is None: proc.terminate();proc.wait(timeout=6)
        for server in servers:server.shutdown();server.server_close()
