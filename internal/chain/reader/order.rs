//! Prints which layers a point is made of, lowest first, as a worker's copy of the cluster's record says.
//! It reads a copy of the worker's folder (log/ and state.rows), never the folder in use.
//!
//! order COPY POINT
use virtax_cluster::proto::chain_layer::Is;
use virtax_cluster::state::{Disks, Points, State, Taken, Volumes};

#[tokio::main(flavor = "current_thread")]
async fn main() -> std::io::Result<()> {
    let mut args = std::env::args().skip(1);
    let (Some(copy), Some(id)) = (args.next(), args.next()) else {
        return Err(std::io::Error::other("usage: order COPY POINT"));
    };
    let replayed = virtax_cluster::raft::replay(std::path::Path::new(&copy), None).await?;
    if let Some(why) = replayed.held {
        return Err(std::io::Error::other(format!("the record is held: {why}")));
    }
    let state: &State = &replayed.state;
    let missing = |what: &str| std::io::Error::other(format!("the record has no {what}"));

    let point = state.table::<Points>().get(&id).ok_or_else(|| missing("such point"))?;
    let shape = point.shape.as_ref().ok_or_else(|| missing("shape of the point"))?;
    let taken = state
        .table::<Taken>()
        .get(&id)
        .and_then(|taken| taken.taken.clone())
        .ok_or_else(|| missing("finished capture of the point"))?;

    let mut disks = Vec::new();
    for disk in &point.disks {
        let size = state.table::<Disks>().get(&disk.disk).ok_or_else(|| missing("disk of the point"))?.size;
        let chain = &state.table::<Volumes>().get(&disk.disk).ok_or_else(|| missing("chain of a disk"))?.chain;
        let layers: Vec<&str> = chain
            .iter()
            .filter(|layer| layer.is() == Is::Frozen)
            .map(|layer| layer.layer.as_str())
            .collect();
        disks.push(serde_json::json!({"name": disk.name, "size": size, "layers": layers}));
    }
    let memory: Vec<_> = taken
        .memory
        .iter()
        .map(|region| serde_json::json!({"at": region.at, "size": region.size, "layers": region.layers}))
        .collect();
    println!(
        "{}",
        serde_json::json!({"point": id, "ready": point.ready, "cpus": shape.cpus, "memory": memory, "disks": disks})
    );
    Ok(())
}
