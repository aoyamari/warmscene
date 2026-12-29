#include <linux/sched.h>
#include <linux/sched/signal.h>
#include <linux/mm_types.h>
#include <linux/mm.h>
#include <linux/fs.h>
#include <linux/blk_types.h>
#include <linux/dcache.h>
#include <linux/pid_namespace.h>
#include <linux/nsproxy.h>
#include <linux/fdtable.h>
#include <linux/fs_struct.h>
#include <linux/mount.h>
#include <linux/pipe_fs_i.h>
#include <linux/net.h>
#include <linux/cred.h>
#include <linux/user_namespace.h>
#include <net/sock.h>
#include <net/inet_sock.h>
#include <net/af_unix.h>
#include <linux/skbuff.h>
#include "slab.h"
#include "../fs/mount.h"
#define O(t,m) asm volatile("\n.ascii \"@@" #t "." #m " %c0\"" :: "i"(offsetof(struct t,m)))
#define V(n,v) asm volatile("\n.ascii \"@@" #n " %c0\"" :: "i"((unsigned long)(v)))
void ofs(void);
void ofs(void){
O(task_struct,tasks);O(task_struct,comm);O(task_struct,pid);O(task_struct,tgid);O(task_struct,mm);O(task_struct,real_parent);O(task_struct,signal);O(task_struct,thread_node);O(task_struct,start_time);O(task_struct,start_boottime);O(task_struct,files);O(task_struct,stack);O(task_struct,fs);O(task_struct,cred);O(task_struct,nsproxy);O(task_struct,exit_state);O(task_struct,flags);
V(THREAD_SIZE,THREAD_SIZE);
O(cred,uid);O(cred,euid);
O(fs_struct,root);O(fs_struct,pwd);O(nsproxy,mnt_ns);
O(signal_struct,thread_head);
O(files_struct,fdt);O(fdtable,max_fds);O(fdtable,fd);O(file,f_inode);O(file,f_mapping);O(file,f_path);O(file,f_op);O(file,private_data);O(file,f_flags);O(file,f_pos);O(path,dentry);O(path,mnt);
O(mm_struct,pgd);O(mm_struct,start_brk);O(mm_struct,brk);O(mm_struct,start_stack);O(mm_struct,arg_start);O(mm_struct,arg_end);O(mm_struct,env_start);O(mm_struct,env_end);O(mm_struct,start_code);O(mm_struct,end_code);O(mm_struct,start_data);O(mm_struct,end_data);O(mm_struct,exe_file);O(mm_struct,map_count);
O(page,flags);O(page,mapping);O(page,__folio_index);O(page,compound_head);O(page,page_type);O(page,_refcount);O(page,_mapcount);O(page,private);O(folio,_large_mapcount);
V(sizeof_page,sizeof(struct page));V(PG_head,PG_head);V(PG_dirty,PG_dirty);V(PG_writeback,PG_writeback);V(PGTY_slab,PGTY_slab);V(PGTY_buddy,PGTY_buddy);V(PGTY_table,PGTY_table);V(PG_reserved,PG_reserved);V(PG_lru,PG_lru);V(PG_swapbacked,PG_swapbacked);V(PG_uptodate,PG_uptodate);
O(address_space,host);O(inode,i_sb);O(inode,i_ino);O(inode,i_nlink);O(inode,i_dentry);O(inode,i_mode);O(inode,i_size);O(inode,i_rdev);
O(super_block,s_type);O(super_block,s_id);O(super_block,s_dev);O(super_block,s_mounts);O(file_system_type,name);
O(dentry,d_u.d_alias);O(dentry,d_name.name);O(dentry,d_parent);O(dentry,d_flags);
O(inode,i_pipe);O(pipe_inode_info,bufs);O(pipe_inode_info,ring_size);O(pipe_buffer,page);V(sizeof_pipe_buffer,sizeof(struct pipe_buffer));O(slab,slab_cache);O(kmem_cache,name);
O(mount,mnt_parent);O(mount,mnt_mountpoint);O(mount,mnt);O(mount,mnt_ns);O(vfsmount,mnt_root);O(vfsmount,mnt_sb);
V(socket_alloc.vfs_inode,offsetof(struct socket_alloc,vfs_inode));O(socket,sk);O(socket,type);O(socket,state);O(socket,ops);
O(sock,__sk_common.skc_family);O(sock,__sk_common.skc_state);O(sock,__sk_common.skc_daddr);O(sock,__sk_common.skc_rcv_saddr);O(sock,__sk_common.skc_dport);O(sock,__sk_common.skc_num);O(sock,__sk_common.skc_v6_daddr);O(sock,__sk_common.skc_v6_rcv_saddr);O(sock,sk_protocol);O(sock,sk_type);O(sock,sk_receive_queue);O(sock,sk_write_queue);O(sk_buff_head,qlen);O(sock,sk_rmem_alloc);
O(task_struct,thread_pid);O(pid,level);O(pid,numbers);V(sizeof_upid,sizeof(struct upid));O(upid,nr);
O(address_space,i_mmap);O(vm_area_struct,shared.rb);O(vm_area_struct,vm_mm);O(vm_area_struct,vm_start);O(vm_area_struct,vm_end);O(vm_area_struct,vm_pgoff);
O(mnt_namespace,mounts);O(mount,mnt_node);O(rb_node,rb_left);O(rb_node,rb_right);
O(unix_sock,addr);O(unix_sock,peer);O(unix_address,len);O(unix_address,name);
}
