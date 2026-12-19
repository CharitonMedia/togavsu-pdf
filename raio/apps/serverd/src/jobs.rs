//! Togavsu: new file for the Togavsu PDF module (raio-serverd).
//!
//! Cooperative cancel flags keyed by the caller's job id, with the desktop
//! shell's rule that a cancel arriving before its job starts is remembered for
//! a minute (`PathOpJobs` in apps/shell).

use std::{
    collections::HashMap,
    sync::{
        atomic::{AtomicBool, Ordering},
        Arc, Condvar, Mutex,
    },
    time::{Duration, Instant},
};

const PENDING_CANCEL_TTL: Duration = Duration::from_secs(60);

#[derive(Default)]
pub struct Jobs {
    state: Mutex<JobState>,
    /// Signalled whenever a job leaves the registry.
    ended: Condvar,
}

#[derive(Default)]
struct JobState {
    active: HashMap<String, Arc<AtomicBool>>,
    pending_cancelled: HashMap<String, Instant>,
    /// Set by [`Jobs::close_and_wait`]: no new job is registered after it.
    closing: bool,
}

/// Removes the job from the registry when the call ends, however it ends.
pub struct JobGuard {
    jobs: Arc<Jobs>,
    id: String,
    pub flag: Arc<AtomicBool>,
}

impl Drop for JobGuard {
    fn drop(&mut self) {
        self.jobs.remove(&self.id);
    }
}

impl Jobs {
    /// Register a running job. `None` when a job with this id is already
    /// running. A job registered while the server is stopping starts
    /// cancelled, so it ends as cancelled at once.
    pub fn register(self: &Arc<Self>, id: &str) -> Option<JobGuard> {
        let mut state = self.state.lock().expect("job lock poisoned");
        prune(&mut state.pending_cancelled);
        if state.active.contains_key(id) {
            return None;
        }
        let flag = Arc::new(AtomicBool::new(state.closing));
        if state.pending_cancelled.remove(id).is_some() {
            flag.store(true, Ordering::Relaxed);
        }
        state.active.insert(id.to_string(), Arc::clone(&flag));
        Some(JobGuard {
            jobs: Arc::clone(self),
            id: id.to_string(),
            flag,
        })
    }

    pub fn cancel(&self, id: &str) {
        let mut state = self.state.lock().expect("job lock poisoned");
        prune(&mut state.pending_cancelled);
        match state.active.get(id) {
            Some(flag) => flag.store(true, Ordering::Relaxed),
            None => {
                state
                    .pending_cancelled
                    .insert(id.to_string(), Instant::now());
            }
        }
    }

    pub fn cancel_all(&self) {
        let state = self.state.lock().expect("job lock poisoned");
        for flag in state.active.values() {
            flag.store(true, Ordering::Relaxed);
        }
    }

    /// Cancel every running job and every job registered from now on, and
    /// wait until each has ended (its worker finished, its staging removed,
    /// its answer written).
    pub fn close_and_wait(&self) {
        let mut state = self.state.lock().expect("job lock poisoned");
        state.closing = true;
        for flag in state.active.values() {
            flag.store(true, Ordering::Relaxed);
        }
        while !state.active.is_empty() {
            state = self.ended.wait(state).expect("job lock poisoned");
        }
    }

    fn remove(&self, id: &str) {
        let mut state = self.state.lock().expect("job lock poisoned");
        state.active.remove(id);
        state.pending_cancelled.remove(id);
        self.ended.notify_all();
    }
}

fn prune(pending: &mut HashMap<String, Instant>) {
    let now = Instant::now();
    pending.retain(|_, at| now.duration_since(*at) <= PENDING_CANCEL_TTL);
}

/// Job ids are caller-made (UUIDs); keep them to a safe, loggable alphabet.
pub fn valid_job_id(id: &str) -> bool {
    !id.is_empty()
        && id.len() <= 128
        && id
            .bytes()
            .all(|byte| byte.is_ascii_alphanumeric() || byte == b'-' || byte == b'_')
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn cancel_before_start_is_remembered() {
        let jobs = Arc::new(Jobs::default());
        jobs.cancel("early");
        let guard = jobs.register("early").expect("register");
        assert!(guard.flag.load(Ordering::Relaxed));
    }

    #[test]
    fn duplicate_running_ids_are_refused_until_the_first_ends() {
        let jobs = Arc::new(Jobs::default());
        let first = jobs.register("same").expect("first");
        assert!(jobs.register("same").is_none());
        drop(first);
        assert!(jobs.register("same").is_some());
    }

    #[test]
    fn closing_cancels_running_and_late_jobs_and_waits_for_them() {
        let jobs = Arc::new(Jobs::default());
        let running = jobs.register("running").expect("register");
        let flag = Arc::clone(&running.flag);
        let closer = {
            let jobs = Arc::clone(&jobs);
            std::thread::spawn(move || jobs.close_and_wait())
        };
        while !flag.load(Ordering::Relaxed) {
            std::thread::yield_now();
        }
        let late = jobs.register("late").expect("register while closing");
        assert!(
            late.flag.load(Ordering::Relaxed),
            "a job registered while closing starts cancelled"
        );
        assert!(!closer.is_finished(), "close waits for the running jobs");
        drop(running);
        assert!(!closer.is_finished(), "close waits for the late job too");
        drop(late);
        closer.join().expect("close returns once every job ended");
    }

    #[test]
    fn job_ids_are_checked() {
        assert!(valid_job_id("0190f1e2-7c3a-7b4e-9d1f-2a3b4c5d6e7f"));
        assert!(!valid_job_id(""));
        assert!(!valid_job_id("../x"));
        assert!(!valid_job_id(&"a".repeat(129)));
    }
}
