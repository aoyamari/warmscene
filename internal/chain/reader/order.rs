//! Prints which layers points are made of, lowest first, and where in the pool the layers lie, as a worker's copy of
//! the cluster's record says: a line of JSON for each point.
//! It reads a copy of the worker's folder (log/ and state.rows), never the folder in use.
//!
//! order COPY POINT...
use std::collections::BTreeSet;
use virtax_cluster::proto::chain_layer::Is;
use virtax_cluster::proto::segment::Use;
use virtax_cluster::proto::stored_layer_name::Name;
use virtax_cluster::state::{Disks, Points, State, Taken, Volumes};

fn other(why: String) -> std::io::Error {
    std::io::Error::other(why)
}

#[tokio::main(flavor = "current_thread")]
async fn main() -> std::process::ExitCode {
    if let Err(why) = read().await {
        eprintln!("{why}");
        return std::process::ExitCode::FAILURE;
    }
    std::process::ExitCode::SUCCESS
}

async fn read() -> std::io::Result<()> {
    let mut args = std::env::args().skip(1);
    let Some(copy) = args.next() else {
        return Err(other("usage: order COPY POINT...".into()));
    };
    let replayed = virtax_cluster::raft::replay(std::path::Path::new(&copy), None).await?;
    if let Some(why) = replayed.held {
        return Err(other(format!("the record is held: {why}")));
    }
    for id in args {
        println!("{}", point(&replayed.state, &id)?);
    }
    Ok(())
}

fn point(state: &State, id: &String) -> std::io::Result<serde_json::Value> {
    let missing = |what: &str| other(format!("the record has no {what} {id}"));
    let point = state.table::<Points>().get(id).ok_or_else(|| missing("point"))?;
    let shape = point.shape.as_ref().ok_or_else(|| missing("shape of point"))?;
    let taken = state
        .table::<Taken>()
        .get(id)
        .and_then(|taken| taken.taken.clone())
        .ok_or_else(|| missing("finished capture of point"))?;

    let (mut on_disk, mut in_memory) = (BTreeSet::new(), BTreeSet::new());
    let mut disks = Vec::new();
    for disk in &point.disks {
        let size = state.table::<Disks>().get(&disk.disk).ok_or_else(|| missing("disk of point"))?.size;
        let chain = &state.table::<Volumes>().get(&disk.disk).ok_or_else(|| missing("disk chain of point"))?.chain;
        let layers: Vec<&str> = chain
            .iter()
            .filter(|layer| layer.is() == Is::Frozen)
            .map(|layer| layer.layer.as_str())
            .collect();
        on_disk.extend(layers.iter().copied());
        disks.push(serde_json::json!({"name": disk.name, "id": disk.disk, "size": size, "layers": layers}));
    }
    let mut memory = Vec::new();
    for region in &taken.memory {
        in_memory.extend(region.layers.iter().map(String::as_str));
        memory.push(serde_json::json!({"at": region.at, "size": region.size, "layers": region.layers}));
    }

    let mut places = Vec::new();
    for segment in state.segments().iter() {
        let layer = match &segment.r#use {
            Some(Use::Held(held)) => held.layer.as_ref(),
            Some(Use::Sealed(sealed)) => sealed.layer.as_ref(),
            Some(Use::Free(_)) | None => None,
        };
        let ours = match layer.and_then(|layer| layer.name.as_ref()) {
            Some(Name::Disk(name)) => on_disk.contains(name.as_str()),
            Some(Name::Memory(name)) => in_memory.contains(name.as_str()),
            Some(Name::State(of)) => of == id,
            None => false,
        };
        if ours {
            places.push(segment.at);
        }
    }
    places.sort_unstable();
    Ok(serde_json::json!({
        "point": id, "ready": point.ready, "cpus": shape.cpus, "memory": memory, "disks": disks, "places": places,
    }))
}
